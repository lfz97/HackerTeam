package engine

import (
	"context"
	"sync"
	"testing"
	"time"

	"HackerTeam/service/engine/config"

	"trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/event"
	"trpc.group/trpc-go/trpc-agent-go/model"
	"trpc.group/trpc-go/trpc-agent-go/runner"
)

// fakeManagedRunner 用于无网络单元测试的 ManagedRunner 替身。
type fakeManagedRunner struct {
	mu        sync.Mutex
	runIDs    []string
	messages  []string
	cancelled []string
	runCalled chan struct{}
	cur       chan *event.Event

	steerIDs      []string
	steerMessages []model.Message
	steerErr      error
}

func newFakeManagedRunner() *fakeManagedRunner {
	return &fakeManagedRunner{runCalled: make(chan struct{}, 8)}
}

func (f *fakeManagedRunner) Run(
	_ context.Context, _ string, _ string, msg model.Message, opts ...agent.RunOption,
) (<-chan *event.Event, error) {
	var ro agent.RunOptions
	for _, o := range opts {
		o(&ro)
	}
	ch := make(chan *event.Event)
	f.mu.Lock()
	f.runIDs = append(f.runIDs, ro.RequestID)
	f.messages = append(f.messages, msg.Content)
	f.cur = ch
	f.mu.Unlock()
	f.runCalled <- struct{}{}
	return ch, nil
}

func (f *fakeManagedRunner) Close() error { return nil }

func (f *fakeManagedRunner) Cancel(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelled = append(f.cancelled, id)
	return true
}

func (f *fakeManagedRunner) RunStatus(string) (runner.RunStatus, bool) {
	return runner.RunStatus{}, false
}

// EnqueueUserMessage 实现框架 steer 队列投递接口。
func (f *fakeManagedRunner) EnqueueUserMessage(requestID string, message model.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.steerErr != nil {
		return f.steerErr
	}
	f.steerIDs = append(f.steerIDs, requestID)
	f.steerMessages = append(f.steerMessages, message)
	return nil
}

func (f *fakeManagedRunner) steerSnapshot() ([]string, []model.Message) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.steerIDs...), append([]model.Message(nil), f.steerMessages...)
}

func (f *fakeManagedRunner) lastRunID() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.runIDs) == 0 {
		return ""
	}
	return f.runIDs[len(f.runIDs)-1]
}

func (f *fakeManagedRunner) cancelIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cancelled...)
}

func (f *fakeManagedRunner) runCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.runIDs)
}

func (f *fakeManagedRunner) closeCurrent() {
	f.mu.Lock()
	ch := f.cur
	f.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

func (f *fakeManagedRunner) sendCurrent(evt *event.Event) {
	f.mu.Lock()
	ch := f.cur
	f.mu.Unlock()
	if ch != nil {
		ch <- evt
		close(ch)
	}
}

func (f *fakeManagedRunner) sentMessages() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.messages...)
}

func newDirectSubmitEngine(fake *fakeManagedRunner) *Engine {
	e := GetEngineService("test")
	e.config.replace(&config.Config{})
	e.AgentRunner_p = &Agentrunner{Runner: fake}
	return e
}

func waitIdle(t *testing.T, e *Engine) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !e.isRunning() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("turn 未在 2s 内结束（running 仍为 true）")
}

func TestSubmitInputGateBusyAndIdle(t *testing.T) {
	fake := newFakeManagedRunner()
	e := newDirectSubmitEngine(fake)

	if !e.SubmitInput("hello") {
		t.Fatal("空闲时必须接受提交")
	}
	<-fake.runCalled
	if e.SubmitInput("second") {
		t.Fatal("turn 进行中必须拒绝提交")
	}
	fake.closeCurrent()
	waitIdle(t, e)

	if !e.SubmitInput("again") {
		t.Fatal("turn 结束后必须恢复可提交")
	}
	<-fake.runCalled
	fake.closeCurrent()
	waitIdle(t, e)

	if got := fake.runCount(); got != 2 {
		t.Fatalf("Run 调用次数=%d, want 2", got)
	}
	if got := len(e.Records()); got != 2 {
		t.Fatalf("用户记录条数=%d, want 2", got)
	}
}

func TestSubmitInputEmptyRejected(t *testing.T) {
	fake := newFakeManagedRunner()
	e := newDirectSubmitEngine(fake)

	if e.SubmitInput("") {
		t.Fatal("空输入必须拒绝（return false）")
	}
	if e.SubmitInput("   ") {
		t.Fatal("纯空白输入同上")
	}
	if e.isRunning() {
		t.Fatal("空输入不得占坑")
	}
	if got := fake.runCount(); got != 0 {
		t.Fatalf("空输入不得触发 Run，got %d", got)
	}
	e.mu.Lock()
	e.retry.streak = 2
	e.mu.Unlock()
	if e.SubmitInput("") {
		t.Fatal("空输入必须拒绝")
	}
	e.mu.Lock()
	streak := e.retry.streak
	e.mu.Unlock()
	if streak != 2 {
		t.Fatalf("空输入不得动预算: streak=%d, want 2", streak)
	}
}

func TestInterruptCancelsCurrentRequestID(t *testing.T) {
	fake := newFakeManagedRunner()
	e := newDirectSubmitEngine(fake)

	e.SubmitInput("hello")
	<-fake.runCalled

	if !e.Interrupt() {
		t.Fatal("运行期 Interrupt 必须返回 true")
	}
	ids := fake.cancelIDs()
	if len(ids) != 1 || ids[0] != fake.lastRunID() {
		t.Fatalf("Cancel 收到 %v, want [%s]（当前 requestID）", ids, fake.lastRunID())
	}
	fake.closeCurrent()
	waitIdle(t, e)
}

func TestPendingCancelConsumedAtRunBoundary(t *testing.T) {
	fake := newFakeManagedRunner()
	e := newDirectSubmitEngine(fake)

	e.tryClaimRunning()
	if !e.Interrupt() {
		t.Fatal("空窗期 Interrupt 应返回 true（信号已接收）")
	}
	if got := len(fake.cancelIDs()); got != 0 {
		t.Fatalf("无 requestID 时不该调 Cancel, got %d", got)
	}
	e.turn("hello", "req-pending-cancel")

	if got := fake.runCount(); got != 0 {
		t.Fatal("取消意图必须在 Run 之前生效（不得发起 Run）")
	}
	if got := noticeKind(t, e); got != NoticeCancelled {
		t.Fatalf("notice=%q, want %q", got, NoticeCancelled)
	}
	if e.isRunning() {
		t.Fatal("turn 结束后 running 必须复位")
	}
}

func TestPendingCancelNotLeakedToNextTurn(t *testing.T) {
	fake := newFakeManagedRunner()
	e := newDirectSubmitEngine(fake)

	e.tryClaimRunning()
	e.Interrupt()
	e.endTurn()

	if !e.SubmitInput("next") {
		t.Fatal("收尾后必须可提交")
	}
	<-fake.runCalled
	fake.closeCurrent()
	waitIdle(t, e)

	if got := fake.runCount(); got != 1 {
		t.Fatalf("下一轮必须真实发起 Run, got %d", got)
	}
	if got := noticeKind(t, e); got == NoticeCancelled {
		t.Fatal("取消意图泄漏：下一轮被误取消")
	}
}

func TestRetryIsCleanEmptyInvocation(t *testing.T) {
	fake := newFakeManagedRunner()
	e := newDirectSubmitEngine(fake)

	if !e.SubmitInput("Q1") {
		t.Fatal("空闲时必须接受提交")
	}
	<-fake.runCalled

	e.mu.Lock()
	e.retry.gap = 5 * time.Millisecond
	e.mu.Unlock()

	fake.sendCurrent(&event.Event{Response: &model.Response{
		Done:  true,
		Error: &model.ResponseError{Type: "api_error", Message: "boom"},
	}})

	<-fake.runCalled
	fake.closeCurrent()
	waitIdle(t, e)

	msgs := fake.sentMessages()
	if len(msgs) != 2 {
		t.Fatalf("Run 次数=%d, want 2（首次+重试）: %v", len(msgs), msgs)
	}
	if msgs[0] != "Q1" {
		t.Fatalf("首次 invocation=%q, want 原始输入", msgs[0])
	}
	if msgs[1] != "" {
		t.Fatalf("重试 invocation=%q, want 空消息（干净重试，不喂错误详情）", msgs[1])
	}
	recs := e.Records()
	if len(recs) == 0 {
		t.Fatal("terminal error 应产生错误记录")
	}
}

func TestInterruptIdleReturnsFalse(t *testing.T) {
	e := newDirectSubmitEngine(newFakeManagedRunner())
	if e.Interrupt() {
		t.Fatal("非运行期 Interrupt 必须返回 false")
	}
}

func TestRetryControllerRegeneratedPerTurn(t *testing.T) {
	fake := newFakeManagedRunner()
	e := newDirectSubmitEngine(fake)

	e.mu.Lock()
	e.retry.streak = 2
	e.retry.retrying = true
	e.retry.cancelRequested = true
	e.mu.Unlock()

	if !e.SubmitInput("next") {
		t.Fatal("提交必须成功")
	}
	e.mu.Lock()
	staleStreak, staleRetrying, staleCancel := e.retry.streak, e.retry.retrying, e.retry.cancelRequested
	e.mu.Unlock()
	if staleStreak != 0 || staleRetrying || staleCancel {
		t.Fatalf("重铸未生效: streak=%d retrying=%v cancel=%v", staleStreak, staleRetrying, staleCancel)
	}

	<-fake.runCalled
	fake.closeCurrent()
	waitIdle(t, e)
	if got := noticeKind(t, e); got == NoticeCancelled {
		t.Fatal("上一轮取消意图泄漏：本轮被误取消")
	}
}
