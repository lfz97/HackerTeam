package taskrun

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/agent/taskrun"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

const (
	guardPendingWaitKey    = "taskrun.guard.pending_wait"
	guardPendingRunIDsKey  = "taskrun.guard.pending_run_ids"
	guardZeroProgressKey   = "taskrun.guard.zero_progress"
	guardPendingNudgeKey   = "taskrun.guard.pending_nudge"
	maxZeroProgressRetries = 3
	nudgeSummaryMaxRunes   = 300
)

// AfterModelGuard 在仍有在途后台 Worker 时拦截模型的早产终态回复（将 Done 置为 false），
// 防止事件循环提前结束而丢弃仍在执行的 Worker 结果。
func (m *Manager) AfterModelGuard(
	ctx context.Context,
	inv *agent.Invocation,
	args *model.AfterModelArgs,
) (*model.AfterModelResult, bool) {
	if m == nil || m.controller == nil || inv == nil || inv.Session == nil || args == nil || args.Response == nil {
		return nil, false
	}
	if args.Error != nil || args.Response.Error != nil {
		return nil, false
	}
	rsp := args.Response
	if rsp.IsPartial || rsp.IsToolCallResponse() || !rsp.IsFinalResponse() {
		return nil, false
	}

	active, err := m.activeSessionRuns(ctx, inv)
	if err != nil || len(active) == 0 {
		return nil, false
	}

	if zeroProgressCount(inv) >= maxZeroProgressRetries {
		inv.SetState(guardZeroProgressKey, 0)
		return nil, false
	}

	ids := make([]string, 0, len(active))
	for _, run := range active {
		if run.ID != "" {
			ids = append(ids, run.ID)
		}
	}
	if len(ids) == 0 {
		return nil, false
	}

	inv.SetState(guardPendingWaitKey, true)
	inv.SetState(guardPendingRunIDsKey, ids)
	return &model.AfterModelResult{
		CustomResponse: blockedControlResponse(rsp),
	}, true
}

// BeforeModelWait 在本轮状态栏生成前阻塞等待至少一个在途 Worker 结束（或上层 ctx 被取消），
// 避免在无事可做时立即重调模型产生空转。返回 waited 表示本次确实等待或捕获到任务完成。
func (m *Manager) BeforeModelWait(ctx context.Context, inv *agent.Invocation) (bool, error) {
	if m == nil || m.controller == nil || inv == nil || inv.Session == nil {
		return false, nil
	}
	pending, _ := inv.GetState(guardPendingWaitKey)
	shouldWait, _ := pending.(bool)
	if !shouldWait {
		return false, nil
	}
	inv.SetState(guardPendingWaitKey, false)

	rawIDs, _ := inv.GetState(guardPendingRunIDsKey)
	inv.SetState(guardPendingRunIDsKey, []string(nil))
	targetIDs, _ := rawIDs.([]string)
	if len(targetIDs) == 0 {
		active, err := m.activeSessionRuns(ctx, inv)
		if err != nil || len(active) == 0 {
			return false, nil
		}
		for _, r := range active {
			targetIDs = append(targetIDs, r.ID)
		}
	}

	// 若目标在两次回调间隙已提前结束，直接收集结果无需阻塞
	finished, stillRunning := m.splitTerminalRuns(ctx, targetIDs)
	if len(finished) > 0 {
		inv.SetState(guardZeroProgressKey, 0)
		inv.SetState(guardPendingNudgeKey, buildCompletionNudge(finished, len(stillRunning)))
		return true, nil
	}
	if len(stillRunning) == 0 {
		return false, nil
	}

	waitErr := m.waitAny(ctx, stillRunning)
	if ctx.Err() != nil {
		return true, ctx.Err()
	}

	finished, _ = m.splitTerminalRuns(ctx, targetIDs)
	activeNow, _ := m.activeSessionRuns(ctx, inv)
	if len(finished) > 0 {
		inv.SetState(guardZeroProgressKey, 0)
		inv.SetState(guardPendingNudgeKey, buildCompletionNudge(finished, len(activeNow)))
		return true, nil
	}

	inv.SetState(guardZeroProgressKey, zeroProgressCount(inv)+1)
	inv.SetState(guardPendingNudgeKey, buildFallbackNudge(len(activeNow), waitErr))
	return true, nil
}

// AppendPendingNudge 在状态栏之后追加非持久化的用户引导消息，保持记忆检索仍使用真实用户输入。
func (m *Manager) AppendPendingNudge(inv *agent.Invocation, req *model.Request) {
	if inv == nil || req == nil {
		return
	}
	raw, ok := inv.GetState(guardPendingNudgeKey)
	if !ok {
		return
	}
	nudge, _ := raw.(string)
	inv.SetState(guardPendingNudgeKey, "")
	if strings.TrimSpace(nudge) == "" {
		return
	}
	req.Messages = append(req.Messages, model.NewUserMessage(nudge))
}

func (m *Manager) activeSessionRuns(ctx context.Context, inv *agent.Invocation) ([]taskrun.Run, error) {
	if inv == nil || inv.Session == nil {
		return nil, nil
	}
	runs, err := m.controller.List(ctx, taskrun.ListFilter{
		OwnerUserID:     inv.Session.UserID,
		ParentSessionID: inv.Session.ID,
	})
	if err != nil {
		return nil, err
	}
	var active []taskrun.Run
	for _, run := range runs {
		if !run.Status.IsTerminal() {
			active = append(active, run)
		}
	}
	return active, nil
}

func (m *Manager) splitTerminalRuns(ctx context.Context, ids []string) (finished []taskrun.Run, stillRunning []string) {
	for _, id := range ids {
		run, err := m.controller.Get(ctx, id)
		if err != nil || run == nil {
			continue
		}
		if run.Status.IsTerminal() {
			finished = append(finished, *run)
		} else {
			stillRunning = append(stillRunning, id)
		}
	}
	return finished, stillRunning
}

func (m *Manager) waitAny(ctx context.Context, runIDs []string) error {
	if len(runIDs) == 0 {
		return nil
	}
	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	type waitOutcome struct {
		run *taskrun.Run
		err error
	}
	ch := make(chan waitOutcome, len(runIDs))
	var wg sync.WaitGroup
	for _, id := range runIDs {
		wg.Add(1)
		go func(runID string) {
			defer wg.Done()
			run, err := m.controller.Wait(waitCtx, runID)
			ch <- waitOutcome{run: run, err: err}
		}(id)
	}

	var firstErr error
	for range len(runIDs) {
		select {
		case <-ctx.Done():
			cancel()
			wg.Wait()
			return ctx.Err()
		case out := <-ch:
			if out.err == nil && out.run != nil && out.run.Status.IsTerminal() {
				cancel()
				wg.Wait()
				return nil
			}
			if firstErr == nil && out.err != nil {
				firstErr = out.err
			}
		}
	}
	wg.Wait()
	return firstErr
}

func blockedControlResponse(src *model.Response) *model.Response {
	if src == nil {
		return &model.Response{Done: false}
	}
	rsp := src.Clone()
	rsp.Done = false
	rsp.IsPartial = false
	rsp.Choices = nil
	rsp.Error = nil
	return rsp
}

func zeroProgressCount(inv *agent.Invocation) int {
	if inv == nil {
		return 0
	}
	raw, ok := inv.GetState(guardZeroProgressKey)
	if !ok {
		return 0
	}
	n, _ := raw.(int)
	return n
}

func buildCompletionNudge(finished []taskrun.Run, remainingRunning int) string {
	parts := make([]string, 0, len(finished))
	for _, r := range finished {
		label := strings.TrimSpace(r.AgentName)
		if label == "" {
			label = "Worker"
		}
		shortID := r.ID
		if len(shortID) > 8 {
			shortID = shortID[:8]
		}
		detail := strings.TrimSpace(r.Summary)
		if detail == "" {
			detail = strings.TrimSpace(r.Error)
		}
		if detail != "" {
			detail = ": " + truncateRunes(strings.Join(strings.Fields(detail), " "), nudgeSummaryMaxRunes)
		}
		parts = append(parts, fmt.Sprintf("%s(%s) %s%s", label, shortID, r.Status, detail))
	}
	return fmt.Sprintf(
		"[TASKRUN] Previous final response was held because background Worker(s) were still running. "+
			"Completed now: %s. Remaining active runs: %d. "+
			"Use get_task_run / read_task_run_transcript / read_file to verify the Worker's deliverables before concluding.",
		strings.Join(parts, "; "), remainingRunning,
	)
}

func buildFallbackNudge(remainingRunning int, waitErr error) string {
	errPart := ""
	if waitErr != nil {
		errPart = fmt.Sprintf(" (wait returned: %v)", waitErr)
	}
	return fmt.Sprintf(
		"[TASKRUN] Previous final response was held because %d background Worker(s) are still running%s. "+
			"Use wait_task_run / read_task_run_transcript / get_task_run to check progress, or cancel_task_run before concluding.",
		remainingRunning, errPart,
	)
}
