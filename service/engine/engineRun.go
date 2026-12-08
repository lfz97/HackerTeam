package engine

import (
	"context"
	"fmt"
	"time"

	"trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

type AgentError struct {
	Error     error
	ErrorType string
}

// turn 执行单轮对话并处理自动重试退避与取消收尾。
func (e *Engine) turn(prompt string, reqID string) {
	// defer endTurn 确保框架 panic 时也能复位运行状态并清理重试瞬态
	defer (*e).endTurn()

	for {
		if e.consumeCancelRequested() {
			// 在 Run 边界兑现取消意图，覆盖退避间隙或注册前空窗的 Esc
			(*e).setNotice(NoticeCancelled, "")
			return
		}
		// 同一 turn 的重试沿用相同 reqID；失败 run 返回前已注销，不会冲突
		err := e.agentRunOnce(context.Background(), prompt, reqID)
		if err == nil {
			// Cancel 会取消 ctx 并掐断完成事件投递，依赖 cancelRequested 兜底发出取消通知
			if e.consumeCancelRequested() {
				(*e).setNotice(NoticeCancelled, "")
			}
			return
		}
		n, exhausted := (*e).retryFail()
		if exhausted {
			(*e).appendTyped("error", fmt.Sprintf("failed %d times in a row, auto-retry stopped. Check network/config and try again.", n))
			return
		}
		// 退避前记录提示，避免等待期间无界面反馈
		(*e).appendTyped("warn", fmt.Sprintf("retrying in %ds (attempt %d/%d)...", (*e).retryBackoff()/time.Second, n, (*e).retryLimit()))
		if !e.retrySleep((*e).retryBackoff()) {
			(*e).setNotice(NoticeCancelled, "")
			return
		}
		// 清空 prompt 做干净重放：原 user 消息已在 session 尾部，不将错误详情喂回模型
		prompt = ""
	}
}

// retrySleep 按短 tick 分片退避等待，以便快速响应取消意图。
func (e *Engine) retrySleep(d time.Duration) bool {
	const tick = 200 * time.Millisecond
	deadline := time.Now().Add(d)
	for {
		remain := time.Until(deadline)
		if remain <= 0 {
			return true
		}
		if e.consumeCancelRequested() {
			return false
		}
		if remain > tick {
			remain = tick
		}
		time.Sleep(remain)
	}
}

// agentRunOnce 执行单次 Runner 调用并将流式事件与错误转发至消息日志。
func (e *Engine) agentRunOnce(Ctx context.Context, userPrompt string, reqID string) *AgentError {
	eventChan, err := (*(*e).AgentRunner_p).Runner.Run(
		Ctx,
		e.config.snapshot().User.UserID,
		(*e).SessionId,
		model.Message{
			Role:    model.RoleUser,
			Content: userPrompt,
		},
		agent.WithRequestID(reqID),
		agent.WithToolCallArgumentsJSONRepairEnabled(true),
		// 开启 pre-LLM 延迟诊断 span，同时关闭诊断事件以免混入事件流
		agent.WithLatencyDiagnostics(true),
		agent.WithLatencyDiagnosticsEvents(false),
	)
	if err != nil {
		err = fmt.Errorf("AgentRunner.Run failed: %v", err)
		(*e).appendTyped("error", err.Error())
		return &AgentError{
			Error:     err,
			ErrorType: "RunError",
		}
	}

	for event := range eventChan {
		if event.Error != nil {
			if event.IsTerminalError() {
				err = fmt.Errorf("event returned TerminalError: %v", event.Error)
				(*e).appendTyped("error", err.Error())
				return &AgentError{
					Error:     err,
					ErrorType: "TerminalError",
				}
			}
			continue

		}
		if (*event).Response != nil && len((*(*event).Response).Choices) > 0 {

			// 收到任意带 Choices 的响应即充值重试预算（代表链路与鉴权健康），切勿改为仅在完成时充值
			(*e).retryRecharge()
			for _, choice := range (*(*event).Response).Choices {
				(*e).emitChoice(choice, (*(*event).Response).IsPartial)
			}

		}
		if event.IsRunnerCompletion() {
			// RunOutcome 仅在显式取消或超时时非 nil，作为取消通知的尽力而为检测
			if event.RunOutcome != nil {
				(*e).setNotice(NoticeCancelled, "")
			}
			break
		}

	}

	return nil

}
