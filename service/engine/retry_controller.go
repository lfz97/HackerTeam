package engine

import "time"

const (
	defaultErrorMaxTimes = 3
	defaultErrorSleepGap = 3 * time.Second
)

// retryController 管理单轮对话的错误重试预算、退避观察态与取消意图（须在 e.mu 锁下访问）。
type retryController struct {
	streak int
	max    int
	gap    time.Duration

	retrying        bool
	cancelRequested bool // 无条件置位的取消意图标志，用于在 Cancel 掐断完成事件后兜底触发 NoticeCancelled
}

func newRetryController(max int, gap time.Duration) retryController {
	return retryController{max: max, gap: gap}
}

func (rc *retryController) canAutoRetry() bool { return rc.streak < rc.max }

// fail 记录一次失败并返回当前连续次数及是否耗尽预算。
func (rc *retryController) fail() (n int, exhausted bool) {
	rc.streak++
	rc.retrying = rc.streak < rc.max
	return rc.streak, rc.streak >= rc.max
}

// recharge 收到健康响应后清零连续失败与退避态，保留 cancelRequested。
func (rc *retryController) recharge() {
	rc.streak = 0
	rc.retrying = false
}

// resetTransient 清理单轮退避与取消瞬态。
func (rc *retryController) resetTransient() {
	rc.retrying = false
	rc.cancelRequested = false
}

func (rc *retryController) limit() int { return rc.max }

func (rc *retryController) backoff() time.Duration { return rc.gap }
