package tui

import (
	"strings"
	"testing"
	"time"
)

type fatalPullView struct {
	*fakeView
	composeCalls int
}

func (v *fatalPullView) RunStateJSON() string {
	return `{"running":false,"fatal":{"text":"fatal exploded","style":"error","waitKey":true}}`
}

func (v *fatalPullView) Records() []string {
	v.composeCalls++
	return nil
}

func TestPullOnceComposesSameFatalOnlyOnce(t *testing.T) {
	engine := &fatalPullView{fakeView: &fakeView{}}
	tu := NewTui(engine)
	const width = 80

	// 排除版本与宽度变化，首次重组只能由 fatal 触发。
	tu.pull.seenVersion = engine.Version()
	tu.pull.composedWidth = width

	first, ok := tu.pullOnce(width)
	if !ok {
		t.Fatal("first pull failed")
	}
	if got := engine.composeCalls; got != 1 {
		t.Fatalf("first fatal triggered %d composes, want 1", got)
	}
	if !strings.Contains(first.view, "fatal exploded") {
		t.Fatalf("first fatal missing from composed view: %q", first.view)
	}

	// 直接让节流窗口过期，避免 sleep；若相同 fatal 被误判为新值，下一帧必重组。
	tu.pull.lastCompose = time.Time{}
	if _, ok := tu.pullOnce(width); !ok {
		t.Fatal("second pull failed")
	}
	if got := engine.composeCalls; got != 1 {
		t.Fatalf("identical fatal triggered another compose: got %d composes, want 1", got)
	}
	if tu.pull.pending {
		t.Fatal("identical fatal left another compose pending")
	}
}
