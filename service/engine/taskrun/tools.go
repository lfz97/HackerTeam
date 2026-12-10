package taskrun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/agent/taskrun"
	"trpc.group/trpc-go/trpc-agent-go/event"
	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/session"
	"trpc.group/trpc-go/trpc-agent-go/tool"
)

const (
	waitToolName       = "wait_task_run"
	transcriptToolName = "read_task_run_transcript"

	defaultTranscriptLimit = 40
	maxTranscriptLimit     = 200

	maxTranscriptContentRunes   = 600
	maxTranscriptReasoningRunes = 300
	maxTranscriptArgsRunes      = 300
)

// WrapTools 包装框架 taskrun 工具集，修正 wait_task_run 超时报错并增强 transcript 可观测性。
// 输入切片若存在 nil、缺少命名声明或待包装工具未实现 CallableTool，立即返回错误避免静默退化。
func WrapTools(raw []tool.Tool, ctrl taskrun.Controller, sess session.Service) ([]tool.Tool, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	wrapped := make([]tool.Tool, 0, len(raw))
	for i, tl := range raw {
		if tl == nil {
			return nil, fmt.Errorf("taskrun: tool at index %d is nil", i)
		}
		decl := tl.Declaration()
		if decl == nil || strings.TrimSpace(decl.Name) == "" {
			return nil, fmt.Errorf("taskrun: tool %T at index %d has nil or unnamed declaration", tl, i)
		}
		switch decl.Name {
		case waitToolName:
			callable, ok := tl.(tool.CallableTool)
			if !ok {
				return nil, fmt.Errorf("taskrun: %s (%T) does not implement tool.CallableTool", decl.Name, tl)
			}
			wrapped = append(wrapped, &waitTaskRunTool{inner: callable, ctrl: ctrl})
		case transcriptToolName:
			callable, ok := tl.(tool.CallableTool)
			if !ok {
				return nil, fmt.Errorf("taskrun: %s (%T) does not implement tool.CallableTool", decl.Name, tl)
			}
			wrapped = append(wrapped, &transcriptTaskRunTool{inner: callable, ctrl: ctrl, sessions: sess})
		default:
			wrapped = append(wrapped, tl)
		}
	}
	return wrapped, nil
}

// waitTaskRunTool 拦截 wait_task_run 的等待窗口超时，将其改写为正常的 running 状态返回。
type waitTaskRunTool struct {
	inner tool.CallableTool
	ctrl  taskrun.Controller
}

type waitTimeoutResult struct {
	*taskrun.Run
	TimedOut       bool   `json:"timed_out"`
	TimeoutSeconds int    `json:"timeout_seconds,omitempty"`
	Elapsed        string `json:"elapsed,omitempty"`
	Note           string `json:"note"`
}

func (t *waitTaskRunTool) Declaration() *tool.Declaration {
	decl := cloneDeclaration(t.inner.Declaration())
	if decl != nil {
		decl.Description = "Wait until one background task run reaches a terminal status. " +
			"If timeout_seconds elapses before completion, returns the current running status instead of an error; " +
			"the run continues in the background."
	}
	return decl
}

func (t *waitTaskRunTool) ToolMetadata() tool.ToolMetadata { return tool.MetadataOf(t.inner) }

func (t *waitTaskRunTool) Call(ctx context.Context, args []byte) (any, error) {
	res, err := t.inner.Call(ctx, args)
	if err == nil {
		return res, nil
	}
	// 仅改写工具自身的 timeout_seconds 到期；ESC / 上层取消产生的错误必须原样透传
	if ctx.Err() != nil || !errors.Is(err, context.DeadlineExceeded) || t.ctrl == nil {
		return res, err
	}

	var in struct {
		ID             string `json:"id"`
		TimeoutSeconds int    `json:"timeout_seconds"`
	}
	if uErr := json.Unmarshal(args, &in); uErr != nil || strings.TrimSpace(in.ID) == "" {
		return res, err
	}
	run, getErr := t.ctrl.Get(ctx, strings.TrimSpace(in.ID))
	if getErr != nil || run == nil {
		return res, err
	}
	if run.Status.IsTerminal() {
		return run, nil
	}

	elapsed := flightElapsed(time.Now(), run.StartedAt, run.CreatedAt)
	toolCalls := 0
	if run.Progress != nil {
		toolCalls = run.Progress.ToolCallCount
	}
	return waitTimeoutResult{
		Run:            run,
		TimedOut:       true,
		TimeoutSeconds: in.TimeoutSeconds,
		Elapsed:        elapsed,
		Note: fmt.Sprintf(
			"Wait window (%ds) elapsed; the run is still %s (elapsed %s, %d tool calls). "+
				"This is NOT a failure — the Worker continues executing in the background. "+
				"You may keep working, call wait_task_run again, inspect progress via read_task_run_transcript, "+
				"or cancel_task_run if it is no longer needed.",
			in.TimeoutSeconds, run.Status, elapsed, toolCalls,
		),
	}, nil
}

// transcriptTaskRunTool 在框架鉴权与入参校验基础上，补齐子会话工具参数、输出摘要和推理片段。
type transcriptTaskRunTool struct {
	inner    tool.CallableTool
	ctrl     taskrun.Controller
	sessions session.Service
}

type transcriptResult struct {
	ID             string            `json:"id,omitempty"`
	Status         taskrun.Status    `json:"status,omitempty"`
	ChildSessionID string            `json:"child_session_id,omitempty"`
	Elapsed        string            `json:"elapsed,omitempty"`
	Progress       *taskrun.Progress `json:"progress,omitempty"`
	Events         []transcriptEvent `json:"events,omitempty"`
}

type transcriptToolCall struct {
	ID        string `json:"id,omitempty"`
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

type transcriptEvent struct {
	ID        string               `json:"id,omitempty"`
	Author    string               `json:"author,omitempty"`
	Object    string               `json:"object,omitempty"`
	Role      model.Role           `json:"role,omitempty"`
	Content   string               `json:"content,omitempty"`
	Reasoning string               `json:"reasoning,omitempty"`
	ToolID    string               `json:"tool_id,omitempty"`
	ToolName  string               `json:"tool_name,omitempty"`
	ToolCalls []transcriptToolCall `json:"tool_calls,omitempty"`
	Error     string               `json:"error,omitempty"`
	Timestamp time.Time            `json:"timestamp,omitempty"`
}

func (t *transcriptTaskRunTool) Declaration() *tool.Declaration {
	decl := cloneDeclaration(t.inner.Declaration())
	if decl != nil {
		decl.Description = "Read recent transcript events from one child task run session, " +
			"including tool call arguments, tool result previews, and assistant reasoning/output snippets."
	}
	return decl
}

func (t *transcriptTaskRunTool) ToolMetadata() tool.ToolMetadata { return tool.MetadataOf(t.inner) }

func (t *transcriptTaskRunTool) Call(ctx context.Context, args []byte) (any, error) {
	// 先委派给内层执行所有权与参数合法性校验，确保权限边界与框架严格一致
	res, err := t.inner.Call(ctx, args)
	if err != nil || t.ctrl == nil || t.sessions == nil {
		return res, err
	}

	var in struct {
		ID    string `json:"id"`
		Limit int    `json:"limit"`
	}
	if uErr := json.Unmarshal(args, &in); uErr != nil || strings.TrimSpace(in.ID) == "" {
		return res, err
	}
	run, getErr := t.ctrl.Get(ctx, strings.TrimSpace(in.ID))
	if getErr != nil || run == nil || strings.TrimSpace(run.ChildSessionID) == "" {
		return res, err
	}

	limit := normalizeTranscriptLimit(in.Limit)
	appName := strings.TrimSpace(run.AppName)
	if appName == "" {
		if inv, ok := agent.InvocationFromContext(ctx); ok && inv != nil && inv.Session != nil {
			appName = strings.TrimSpace(inv.Session.AppName)
		}
	}
	if appName == "" {
		appName = strings.TrimSpace(run.ParentAppName)
	}
	child, sErr := t.sessions.GetSession(
		ctx,
		session.Key{
			AppName:   appName,
			UserID:    run.OwnerUserID,
			SessionID: run.ChildSessionID,
		},
		session.WithEventNum(limit),
	)
	if sErr != nil || child == nil {
		return res, err
	}

	events := child.GetEvents()
	if len(events) > limit {
		events = events[len(events)-limit:]
	}
	return transcriptResult{
		ID:             run.ID,
		Status:         run.Status,
		ChildSessionID: run.ChildSessionID,
		Elapsed:        flightElapsed(time.Now(), run.StartedAt, run.CreatedAt),
		Progress:       run.Progress,
		Events:         buildTranscriptEvents(events),
	}, nil
}

func buildTranscriptEvents(events []event.Event) []transcriptEvent {
	if len(events) == 0 {
		return nil
	}
	out := make([]transcriptEvent, 0, len(events))
	for i := range events {
		evt := &events[i]
		if evt.Response != nil && evt.Response.IsPartial {
			continue
		}
		te := transcriptEvent{
			ID:        evt.ID,
			Author:    evt.Author,
			Timestamp: evt.Timestamp,
		}
		if evt.Response != nil {
			te.Object = evt.Response.Object
			if evt.Response.Error != nil {
				te.Error = evt.Response.Error.Message
			}
			for _, ch := range evt.Response.Choices {
				mergeTranscriptMsg(&te, ch.Message)
				mergeTranscriptMsg(&te, ch.Delta)
			}
		}
		out = append(out, te)
	}
	return out
}

func mergeTranscriptMsg(out *transcriptEvent, msg model.Message) {
	if out == nil {
		return
	}
	if out.Role == "" && msg.Role != "" {
		out.Role = msg.Role
	}
	if out.Content == "" && msg.Content != "" {
		out.Content = truncateRunes(msg.Content, maxTranscriptContentRunes)
	}
	if out.Reasoning == "" && strings.TrimSpace(msg.ReasoningContent) != "" {
		out.Reasoning = truncateHeadTailRunes(strings.TrimSpace(msg.ReasoningContent), maxTranscriptReasoningRunes)
	}
	if out.ToolID == "" && msg.ToolID != "" {
		out.ToolID = msg.ToolID
	}
	if out.ToolName == "" && msg.ToolName != "" {
		out.ToolName = msg.ToolName
	}
	for _, tc := range msg.ToolCalls {
		name := strings.TrimSpace(tc.Function.Name)
		if name == "" {
			continue
		}
		out.ToolCalls = append(out.ToolCalls, transcriptToolCall{
			ID:        tc.ID,
			Name:      name,
			Arguments: truncateRunes(strings.TrimSpace(string(tc.Function.Arguments)), maxTranscriptArgsRunes),
		})
	}
}

func normalizeTranscriptLimit(limit int) int {
	if limit <= 0 {
		return defaultTranscriptLimit
	}
	if limit > maxTranscriptLimit {
		return maxTranscriptLimit
	}
	return limit
}

func cloneDeclaration(src *tool.Declaration) *tool.Declaration {
	if src == nil {
		return nil
	}
	cp := *src
	return &cp
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || s == "" {
		return ""
	}
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	return string(rs[:maxRunes]) + "...(truncated)"
}

// truncateHeadTailRunes 同时保留推理开头与末尾结论，便于父代理快速判断当前方向。
func truncateHeadTailRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || s == "" {
		return ""
	}
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	head := maxRunes / 2
	tail := maxRunes - head
	return string(rs[:head]) + " ... " + string(rs[len(rs)-tail:])
}
