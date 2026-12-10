package engine

import (
	"context"
	"time"

	"trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

const taskRunWaitingNotice = "background Worker running; waiting for completion..."

// injectFlightStatus 将当前会话在途及最近结束的 task run 摘要追加到状态栏。
func (e *Engine) injectFlightStatus(ctx context.Context, status *string) {
	if (*e).tasks == nil {
		return
	}
	(*e).tasks.AppendFlightStatus(ctx, status)
}

// beforeTaskRunWait 在 BeforeModel 状态栏生成前检查并阻塞等待在途后台 Worker（由 AfterModelGuard 置位触发）。
func (e *Engine) beforeTaskRunWait(ctx context.Context) error {
	if (*e).tasks == nil {
		return nil
	}
	inv, _ := agent.InvocationFromContext(ctx)
	waited, err := (*e).tasks.BeforeModelWait(ctx, inv)
	if waited || err != nil {
		e.clearTaskRunNotice()
	}
	return err
}

// appendTaskRunNudge 将阻塞等待结束后生成的非持久化 [TASKRUN] 唤醒消息追加在状态栏之后。
func (e *Engine) appendTaskRunNudge(ctx context.Context, req *model.Request) {
	if (*e).tasks == nil {
		return
	}
	inv, _ := agent.InvocationFromContext(ctx)
	(*e).tasks.AppendPendingNudge(inv, req)
}

// afterTaskRunGuard 在仍有后台 Worker 运行时拦截早产终态回复，回滚流式尾增量并提示等待中。
func (e *Engine) afterTaskRunGuard(ctx context.Context, args *model.AfterModelArgs) (*model.AfterModelResult, error) {
	if (*e).tasks == nil {
		return nil, nil
	}
	inv, _ := agent.InvocationFromContext(ctx)
	res, blocked := (*e).tasks.AfterModelGuard(ctx, inv, args)
	if !blocked {
		return nil, nil
	}
	e.discardTrailingDeltas()
	e.setNotice(NoticeWarning, taskRunWaitingNotice)
	return res, nil
}

// clearTaskRunNotice 仅清除本守卫设置的等待中提示，避免误清其它系统通知（如 NoticeCancelled）。
func (e *Engine) clearTaskRunNotice() {
	e.mu.Lock()
	if e.notice.Kind == NoticeWarning && e.notice.Text == taskRunWaitingNotice {
		e.notice = notice{Kind: NoticeNone, SetAt: time.Now()}
	}
	e.mu.Unlock()
}
