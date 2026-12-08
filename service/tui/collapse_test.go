package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"trpc.group/trpc-go/trpc-agent-go/model"
)

func mm(role, reasoning, content string) model.Message {
	return model.Message{Role: model.Role(role), ReasoningContent: reasoning, Content: content}
}

func TestComposeBlocksJoinEquivalence(t *testing.T) {
	blocks := []viewBlock{{text: "a"}, {text: "b\nc"}, {text: "d"}}
	got, spans := composeBlocks(blocks)
	if got != "a\n\nb\nc\n\nd" {
		t.Fatalf("join broken: %q", got)
	}
	if len(spans) != 0 {
		t.Fatalf("no id → no spans, got %#v", spans)
	}
}

func TestComposeBlocksSpanLines(t *testing.T) {
	blocks := []viewBlock{
		{text: "banner"},
		{id: "think:1", text: "l1\nl2\nl3"},
		{text: "body"},
		{id: "tool:2", text: "▸ x"},
	}
	_, spans := composeBlocks(blocks)
	if len(spans) != 2 || spans[0].start != 2 || spans[0].id != "think:1" ||
		spans[1].start != 8 || spans[1].id != "tool:2" {
		t.Fatalf("spans broken: %#v", spans)
	}
}

func TestHeaderIDAtOnlyFirstLine(t *testing.T) {
	spans := []blockSpan{{start: 2, id: "think:1"}, {start: 7, id: "tool:2"}}
	if id, ok := headerIDAt(spans, 2); !ok || id != "think:1" {
		t.Fatalf("header line miss: %q %v", id, ok)
	}
	if _, ok := headerIDAt(spans, 3); ok {
		t.Fatalf("body line must not be a hit zone")
	}
	if _, ok := headerIDAt(spans, 5); ok {
		t.Fatalf("non-block line must not be a hit zone")
	}
}

func TestSpanByID(t *testing.T) {
	spans := []blockSpan{{start: 2, id: "a"}, {start: 9, id: "b"}}
	if s, ok := spanByID(spans, "b"); !ok || s.start != 9 {
		t.Fatalf("spanByID broken: %#v %v", s, ok)
	}
	if _, ok := spanByID(spans, "c"); ok {
		t.Fatalf("missing id must not match")
	}
}

func TestExpandStateToggleAndClearTail(t *testing.T) {
	e := newExpandState()
	if e.expanded("x") {
		t.Fatalf("default must be collapsed")
	}
	if !e.toggle("x") {
		t.Fatalf("first toggle → expanded")
	}
	if e.expanded("tail:think") {
		t.Fatalf("clean state has no tail entry")
	}
	e.m[tailThinkID] = true
	e.clearTail()
	if e.expanded(tailThinkID) {
		t.Fatalf("clearTail must purge tail entry")
	}
	if !e.expanded("x") {
		t.Fatalf("clearTail must not touch other blocks")
	}
	e.reset()
	if e.expanded("x") {
		t.Fatalf("reset must clear all")
	}
}

func TestMouseClickTogglesAndAnchors(t *testing.T) {
	tu := NewTui(&fakeView{})
	tu.spans = []blockSpan{{start: 5, id: "tool:3"}}
	tu.vp.SetHeight(10)
	tu.vp.SetWidth(80)
	tu.vp.SetContent(strings.Repeat("pad\n", 20))
	tu.vp.SetYOffset(3)

	tu.mouseClickHandler(tea.MouseClickMsg{X: 0, Y: 2, Button: tea.MouseRight})
	if tu.expand.expanded("tool:3") {
		t.Fatalf("right click must not toggle")
	}
	tu.mouseClickHandler(tea.MouseClickMsg{X: 0, Y: 2, Button: tea.MouseLeft})
	if !tu.expand.expanded("tool:3") {
		t.Fatalf("left click on header must toggle")
	}
	if tu.anchor == nil || tu.anchor.id != "tool:3" || tu.anchor.row != 2 {
		t.Fatalf("anchor broken: %+v", tu.anchor)
	}
	if !tu.forceCompose.Load() {
		t.Fatalf("click must bypass compose throttle")
	}
	tu.mouseClickHandler(tea.MouseClickMsg{X: 0, Y: 2, Button: tea.MouseLeft})
	if tu.expand.expanded("tool:3") {
		t.Fatalf("second click must collapse")
	}
	tu.anchor = nil
	tu.forceCompose.Store(false)
	tu.mouseClickHandler(tea.MouseClickMsg{X: 0, Y: 0, Button: tea.MouseLeft})
	if tu.anchor != nil || tu.forceCompose.Load() {
		t.Fatalf("miss click must be a no-op")
	}
}

func TestMouseClickBelowViewportIsNoop(t *testing.T) {
	tu := NewTui(&fakeView{})
	tu.vp.SetHeight(10)
	tu.vp.SetWidth(80)
	tu.vp.SetContent(strings.Repeat("pad\n", 30))

	tu.spans = []blockSpan{{start: 13, id: "tool:99"}}
	tu.mouseClickHandler(tea.MouseClickMsg{X: 0, Y: 13, Button: tea.MouseLeft})
	if tu.expand.expanded("tool:99") || tu.anchor != nil {
		t.Fatalf("click below viewport must be a no-op")
	}

	tu.spans = []blockSpan{{start: 9, id: "tool:98"}}
	tu.mouseClickHandler(tea.MouseClickMsg{X: 0, Y: 9, Button: tea.MouseLeft})
	if !tu.expand.expanded("tool:98") {
		t.Fatalf("click on last viewport row must still hit")
	}
}

func TestThinkingCollapsedAndExpand(t *testing.T) {
	fake := &fakeView{records: []string{
		engineWireToolRecord(t, "message", mm("assistant", "deep thought\n"+strings.Repeat("more ", 50), "")),
	}}
	tu := NewTui(fake)
	tu.pull.width = 120
	view, spans := tu.composeView(tu.pull)
	flat := ansi.Strip(view)
	if !strings.Contains(flat, "▸") || !strings.Contains(flat, "Thinking · ") {
		t.Fatalf("want collapsed thinking line:\n%s", flat)
	}
	if strings.Contains(flat, "deep thought") {
		t.Fatalf("collapsed thinking leaked content:\n%s", flat)
	}
	if len(spans) != 1 || spans[0].id != "think:0" || spans[0].start != 0 {
		t.Fatalf("spans broken: %#v", spans)
	}
	tu.expand.toggle("think:0")
	view, _ = tu.composeView(tu.pull)
	flat = ansi.Strip(view)
	if !strings.Contains(flat, "▾") || !strings.Contains(flat, "deep thought") {
		t.Fatalf("expanded thinking broken:\n%s", flat)
	}
	if line0 := strings.Split(flat, "\n")[0]; !strings.Contains(line0, "Thinking") {
		t.Fatalf("expanded header must be line 0: %q", line0)
	}
}

func TestThinkingDeltaAndFinalizeNoDuplicate(t *testing.T) {
	thinking := "same reasoning text"
	fake := &fakeView{records: []string{
		engineWireToolRecord(t, "delta", mm("assistant", thinking, "")),
		engineWireToolRecord(t, "message", mm("assistant", thinking, "answer")),
	}}
	tu := NewTui(fake)
	tu.pull.width = 120
	view, spans := tu.composeView(tu.pull)
	if len(spans) != 1 || spans[0].id != "think:1" {
		t.Fatalf("want exactly one thinking span, got %#v", spans)
	}
	tu.expand.toggle("think:1")
	view, _ = tu.composeView(tu.pull)
	if n := strings.Count(ansi.Strip(view), thinking); n != 1 {
		t.Fatalf("thinking rendered %d times, want 1:\n%s", n, ansi.Strip(view))
	}
}

func TestTailExpansionSurvivesStreamingCollapsesAtFinalize(t *testing.T) {
	fake := &fakeView{records: []string{
		engineWireToolRecord(t, "delta", mm("assistant", "streaming thought", "")),
	}}
	tu := NewTui(fake)
	tu.pull.width = 120
	view, spans := tu.composeView(tu.pull)
	if len(spans) != 1 || spans[0].id != tailThinkID {
		t.Fatalf("live tail must use pseudo id: %#v", spans)
	}
	tu.expand.toggle(tailThinkID)
	tu.spans = spans

	fake.records = append(fake.records,
		engineWireToolRecord(t, "delta", mm("assistant", "streaming thought", "")))
	view, spans = tu.composeView(tu.pull)
	if !strings.Contains(ansi.Strip(view), "streaming thought") {
		t.Fatalf("live tail must stay expanded across recomposes:\n%s", ansi.Strip(view))
	}
	if len(spans) != 1 || spans[0].id != tailThinkID {
		t.Fatalf("still-live tail id broken: %#v", spans)
	}
	tu.applyFrame(frameMsg{view: view, spans: spans})
	if !tu.expand.expanded(tailThinkID) {
		t.Fatalf("live tail expansion must survive frames while streaming")
	}

	fake.records = append(fake.records,
		engineWireToolRecord(t, "message", mm("assistant", "streaming thought", "done")))
	view, spans = tu.composeView(tu.pull)
	if strings.Contains(ansi.Strip(view), "streaming thought") {
		t.Fatalf("finalized thinking must be collapsed after finalize:\n%s", ansi.Strip(view))
	}
	if len(spans) != 1 || spans[0].id != "think:2" {
		t.Fatalf("finalized thinking id broken: %#v", spans)
	}
	tu.applyFrame(frameMsg{view: view, spans: spans})
	if tu.expand.expanded(tailThinkID) {
		t.Fatalf("stale tail:think entry leaked into next step")
	}

	tu.expand.toggle("think:2")
	view, _ = tu.composeView(tu.pull)
	if !strings.Contains(ansi.Strip(view), "streaming thought") {
		t.Fatalf("expanded finalized thinking lost content")
	}
}

func TestApplyFrameClearsTailOnlyOnConsumption(t *testing.T) {
	tu := NewTui(&fakeView{})
	tu.expand.m[tailThinkID] = true

	tu.spans = []blockSpan{{start: 3, id: tailThinkID}}
	tu.applyFrame(frameMsg{view: "x", spans: []blockSpan{{start: 3, id: tailThinkID}}})
	if !tu.expand.expanded(tailThinkID) {
		t.Fatalf("tail still present must not be cleared")
	}

	tu.applyFrame(frameMsg{view: "x", spans: []blockSpan{{start: 3, id: "think:1"}}})
	if tu.expand.expanded(tailThinkID) {
		t.Fatalf("tail consumed must be cleared")
	}

	tu.expand.m[tailThinkID] = true
	tu.applyFrame(frameMsg{view: "x", spans: []blockSpan{{start: 3, id: "think:1"}}})
	if !tu.expand.expanded(tailThinkID) {
		t.Fatalf("no tail in old frame must be a no-op")
	}
}

func truncAnsi(s string, n int) string {
	flat := ansi.Strip(s)
	if len(flat) <= n {
		return flat
	}
	return flat[:n] + "…"
}

func TestCollapsedLinesWithinWidth(t *testing.T) {
	cases := []struct {
		name  string
		build func(w int) string
	}{
		{"折叠思考行", func(_ int) string {
			return msgIndent.Render(thinkingCollapsedView(strings.Repeat("c", 3000)))
		}},
		{"折叠工具行-长路径", func(w int) string {
			return msgIndent.Render(toolCollapsedView("read_file", []byte(`{"path":"`+strings.Repeat("/", 200)+`f.go"}`), "", w))
		}},
		{"折叠工具行-长参数", func(w int) string {
			return msgIndent.Render(toolCollapsedView("command_run", []byte(`{"process":"bash","args":["-c","`+strings.Repeat("x", 300)+`"]}`), "", w))
		}},
	}
	for _, w := range []int{120, 40} {
		for _, c := range cases {
			for i, ln := range strings.Split(c.build(w), "\n") {
				if lw := ansi.StringWidth(ln); lw > w {
					t.Errorf("w=%d %s line %d overflows (%d > %d): %q", w, c.name, i, lw, w, truncAnsi(ln, 60))
				}
			}
		}
	}
}

func TestToolArgSummaryStartTaskRun(t *testing.T) {
	cases := []struct {
		name   string
		args   string
		result string
		want   string
	}{
		{
			name: "agent 来自参数",
			args: `{"agent_name":"Worker","task":"task_id: TASK-1\n\nOBJECTIVE: 扫 10 个端口\n\nSCOPE: x","mode":"async"}`,
			want: "Worker · 扫 10 个端口",
		},
		{
			name:   "agent 省略时取结果",
			args:   `{"task":"task_id: TASK-1\n\nOBJECTIVE: Batch-decode 10 files","mode":"async"}`,
			result: `{"id":"r1","agent_name":"Worker","status":"running"}`,
			want:   "Worker · Batch-decode 10 files",
		},
		{
			name: "没有 OBJECTIVE 取首个非 task_id 行",
			args: `{"task":"task_id: TASK-2\n先读 README","mode":"async"}`,
			want: "先读 README",
		},
	}
	for _, c := range cases {
		if got := toolArgSummary("start_task_run", []byte(c.args), c.result, 120); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}

	got := toolArgSummary("start_task_run", []byte(cases[1].args), "", 20)
	if w := ansi.StringWidth(got); w > 20 {
		t.Errorf("summary over budget: %q (%d > 20)", got, w)
	}
}

func TestBoundaryFlushAssignsStableID(t *testing.T) {
	fake := &fakeView{records: []string{
		engineWireToolRecord(t, "delta", mm("assistant", "partial think", "")),
		`{"type":"user","text":"next question"}`,
	}}
	tu := NewTui(fake)
	tu.pull.width = 120
	_, spans := tu.composeView(tu.pull)
	if len(spans) != 1 || spans[0].id != "think:1" {
		t.Fatalf("boundary flush id broken: %#v", spans)
	}
	_, spans = tu.composeView(tu.pull)
	if spans[0].id != "think:1" {
		t.Fatalf("replay must be deterministic: %#v", spans)
	}
}

func TestApplyFrameAnchorPinsHeaderRow(t *testing.T) {
	tu := NewTui(&fakeView{})
	tu.vp.SetHeight(10)
	tu.vp.SetWidth(80)
	tu.anchor = &scrollAnchor{id: "tool:1", row: 2}
	m := frameMsg{
		view:  strings.Repeat("line\n", 100),
		spans: []blockSpan{{start: 40, id: "tool:1"}},
	}
	tu.applyFrame(m)
	if got := tu.vp.YOffset(); got != 38 {
		t.Fatalf("anchor must pin block header to click row: YOffset=%d want 38", got)
	}
	if tu.anchor != nil {
		t.Fatalf("anchor must be consumed")
	}
	m2 := frameMsg{view: m.view, spans: m.spans}
	tu.applyFrame(m2)
	if got := tu.vp.YOffset(); got != 38 {
		t.Fatalf("stale anchor must not reapply: YOffset=%d", got)
	}
}

func TestStaleFrameDoesNotConsumeAnchor(t *testing.T) {
	tu := NewTui(&fakeView{})
	tu.vp.SetHeight(10)
	tu.vp.SetWidth(80)
	tu.expand.toggle("tool:1")
	ver := tu.expand.version()
	tu.anchor = &scrollAnchor{id: "tool:1", row: 2, ver: ver}

	view := strings.Repeat("line\n", 100)
	spans := []blockSpan{{start: 40, id: "tool:1"}}
	tu.applyFrame(frameMsg{view: view, spans: spans, expandVer: ver - 1})
	if tu.anchor == nil {
		t.Fatalf("stale frame must not consume anchor")
	}

	tu.vp.SetYOffset(0) // 避免处于底部时被底部跟随覆盖
	tu.applyFrame(frameMsg{view: view, spans: spans, expandVer: ver})
	if tu.anchor != nil {
		t.Fatalf("post-click frame must consume anchor")
	}
	if got := tu.vp.YOffset(); got != 38 {
		t.Fatalf("anchor must pin on post-click frame: YOffset=%d want 38", got)
	}
}

func TestExpandedThinkingIndentAligned(t *testing.T) {
	fake := &fakeView{records: []string{
		engineWireToolRecord(t, "message", mm("assistant", "first line\nsecond line", "")),
	}}
	tu := NewTui(fake)
	tu.pull.width = 80
	tu.expand.toggle("think:0")
	view, _ := tu.composeView(tu.pull)
	lines := strings.Split(ansi.Strip(view), "\n")
	if len(lines) < 2 {
		t.Fatalf("expanded thinking too short:\n%s", ansi.Strip(view))
	}
	headCol := strings.Index(lines[0], "▾")
	bodyCol := strings.Index(lines[1], "│")
	if headCol < 0 || bodyCol < 0 {
		t.Fatalf("missing header/body markers: %q / %q", lines[0], lines[1])
	}
	if headCol != bodyCol {
		t.Fatalf("thinking body double-indented: header col %d, body border col %d\n%s",
			headCol, bodyCol, ansi.Strip(view))
	}
}

func TestClearResetsExpandOnlyOnSuccess(t *testing.T) {
	fake := &fakeView{denyClear: true}
	tu := NewTui(fake)
	tu.expand.toggle("think:0")
	tu.anchor = &scrollAnchor{id: "think:0", row: 1, ver: tu.expand.version()}
	tu.forceCompose.Store(false)

	// running 拒绝时不得重置展开态
	tu.dispatchSlash("/clear")
	if !tu.expand.expanded("think:0") {
		t.Fatalf("rejected /clear must not reset expand state")
	}
	if tu.anchor == nil || tu.forceCompose.Load() {
		t.Fatalf("rejected /clear must not touch anchor/forceCompose")
	}

	fake.denyClear = false
	tu.dispatchSlash("/clear")
	if tu.expand.expanded("think:0") {
		t.Fatalf("successful /clear must reset expand state")
	}
	if tu.anchor != nil || !tu.forceCompose.Load() {
		t.Fatalf("successful /clear must clear anchor and force recompose")
	}
}

func TestNewResetsExpandOnlyOnSuccess(t *testing.T) {
	fake := &fakeView{denyNew: true}
	tu := NewTui(fake)
	tu.expand.toggle("think:0")
	tu.anchor = &scrollAnchor{id: "think:0", row: 1, ver: tu.expand.version()}
	tu.forceCompose.Store(false)

	tu.dispatchSlash("/new")
	if !tu.expand.expanded("think:0") {
		t.Fatalf("rejected /new must not reset expand state")
	}
	if tu.anchor == nil || tu.forceCompose.Load() {
		t.Fatalf("rejected /new must not touch anchor/forceCompose")
	}

	fake.denyNew = false
	tu.dispatchSlash("/new")
	if tu.expand.expanded("think:0") {
		t.Fatalf("successful /new must reset expand state")
	}
	if tu.anchor != nil || !tu.forceCompose.Load() {
		t.Fatalf("successful /new must clear anchor and force recompose")
	}
}

func TestNewKeepsExpandWhenClearRejected(t *testing.T) {
	fake := &fakeView{denyClear: true}
	tu := NewTui(fake)
	tu.expand.toggle("think:0")
	tu.anchor = &scrollAnchor{id: "think:0", row: 1, ver: tu.expand.version()}
	tu.forceCompose.Store(false)

	tu.dispatchSlash("/new")
	if !tu.expand.expanded("think:0") {
		t.Fatalf("rejected /clear must not reset expand state")
	}
	if tu.anchor == nil || tu.forceCompose.Load() {
		t.Fatalf("rejected /clear must not touch anchor/forceCompose")
	}
}

func TestCheckoutSessionResetsExpand(t *testing.T) {
	tu := NewTui(&fakeView{})
	tu.expand.toggle("think:0")
	tu.anchor = &scrollAnchor{id: "think:0", row: 1, ver: tu.expand.version()}
	tu.forceCompose.Store(false)

	if !tu.checkoutSession("session-1") {
		t.Fatalf("checkout must succeed")
	}
	if tu.expand.expanded("think:0") {
		t.Fatalf("checkout must reset expand state")
	}
	if tu.anchor != nil || !tu.forceCompose.Load() {
		t.Fatalf("checkout must clear anchor and force recompose")
	}
}
