package engine

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// setRunning 直接设置运行状态，仅供测试模拟忙碌态。
func (e *Engine) setRunning(running bool) {
	e.mu.Lock()
	e.runState.Running = running
	e.mu.Unlock()
}

func noticeKind(t *testing.T, e *Engine) string {
	t.Helper()
	var n struct {
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal([]byte(e.NoticeJSON()), &n); err != nil {
		t.Fatalf("notice json: %v", err)
	}
	return n.Kind
}

func TestNewConversationResetsSessionAndRecords(t *testing.T) {
	e := &Engine{}
	e.appendTyped(RecUser, "old message")
	before := e.Version()

	if !e.NewConversation() {
		t.Fatal("NewConversation must succeed when idle")
	}
	recs := e.Records()
	if len(recs) != 1 {
		t.Fatalf("NewConversation must clear old records and leave only /new, got %d: %v", len(recs), recs)
	}
	var only struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(recs[0]), &only); err != nil {
		t.Fatalf("slash record json: %v", err)
	}
	if only.Type != RecSlash || only.Text != "/new" {
		t.Fatalf("record=%+v, want slash /new", only)
	}
	// 清屏与追加 /new 各递增一次版本
	if e.Version() != before+2 {
		t.Fatalf("NewConversation must bump version twice: before=%d after=%d", before, e.Version())
	}
	if e.SessionId == "" {
		t.Fatal("/new must reset the session id")
	}
	if got := noticeKind(t, e); got != NoticeNewConversation {
		t.Fatalf("notice kind=%q, want %q", got, NoticeNewConversation)
	}
}

func TestNewConversationRejectedWhileRunning(t *testing.T) {
	e := &Engine{}
	e.appendTyped(RecUser, "keep me")
	e.setRunning(true)
	before := e.Version()

	if e.NewConversation() {
		t.Fatal("NewConversation must reject while running")
	}
	if got := e.Records(); len(got) != 1 {
		t.Fatalf("rejected /new must keep records, got %d: %v", len(got), got)
	}
	if e.Version() != before {
		t.Fatalf("rejected /new must not bump version: before=%d after=%d", before, e.Version())
	}
	if got := noticeKind(t, e); got != NoticeWarning {
		t.Fatalf("notice kind=%q, want %q", got, NoticeWarning)
	}
}

func TestInterruptCancelsTurnContext(t *testing.T) {
	e := GetEngineService("test")
	e.setRunning(true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.setRunCancel(cancel)

	e.Interrupt()

	select {
	case <-ctx.Done():
	default:
		t.Fatal("Interrupt must cancel the turn context")
	}
}

func TestShutdownWaitsForInflightTurn(t *testing.T) {
	e := &Engine{AgentRunner_p: &Agentrunner{Runner: newFakeManagedRunner()}}
	if !e.beginTurn() {
		t.Fatal("beginTurn failed on idle engine")
	}
	release := make(chan struct{})
	go func() {
		defer e.turnWG.Done()
		<-release
	}()

	// 50ms 后才放行 turn，Shutdown 必须等到它退出而不是提前关闭运行时
	go func() {
		time.Sleep(50 * time.Millisecond)
		close(release)
	}()

	start := time.Now()
	e.Shutdown()
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Fatalf("Shutdown returned in %v, want to wait for in-flight turn", elapsed)
	}
	if e.beginTurn() {
		t.Fatal("new turn must be rejected after shutdown")
	}
}
