package engine

import (
	"encoding/json"
	"testing"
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
