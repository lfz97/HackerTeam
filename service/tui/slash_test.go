package tui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// recordingView 记录斜杠命令与输入提交调用以供断言。
type recordingView struct {
	fakeView
	shutdown, newConv, clear int
	submitted                string
	goalObjective            string
	goalErr                  error
}

func (r *recordingView) Shutdown()             { r.shutdown++ }
func (r *recordingView) NewConversation() bool { r.newConv++; return true }
func (r *recordingView) ClearRecords() bool    { r.clear++; return true }
func (r *recordingView) SubmitInput(line string) bool {
	r.submitted = line
	return true
}
func (r *recordingView) StartGoal(objective string) error {
	r.goalObjective = objective
	if r.goalErr != nil {
		return r.goalErr
	}
	if strings.TrimSpace(objective) == "" {
		return errors.New("goal objective is required")
	}
	return nil
}

func newSlashTestTUI() (*TUI, *recordingView) {
	e := &recordingView{}
	ta, _ := NewPrettyTextArea(0, 1, 0)
	return &TUI{
		engine:     e,
		ta:         ta,
		vp:         NewPrettyViewport(0, 1),
		slashPopup: newSlashPopup(),
		resume:     newResumeList(),
		expand:     newExpandState(),
	}, e
}

func TestSlashToken(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"/", true}, {"/re", true}, {"/resume", true},
		{"", false}, {"re", false}, {"hello", false}, {"a/b", false},
		{"/resume ", false}, {"/re sume", false}, {"/resume x", false},
	}
	for _, c := range cases {
		if _, ok := slashToken(c.in); ok != c.want {
			t.Errorf("slashToken(%q) ok=%v, want %v", c.in, ok, c.want)
		}
	}
}

func TestSlashPopupVisibilityIsDerived(t *testing.T) {
	tt, _ := newSlashTestTUI()

	cases := []struct {
		input       string
		wantVisible bool
		wantCount   int
		wantFirst   string
	}{
		{"/", true, len(slashRegistry), slashRegistry[0].cmd},
		{"/re", true, 1, "/resume"},
		{"/n", true, 1, "/new"},
		{"/c", true, 1, "/clear"},
		{"/g", true, 1, "/goal"},
		{"/e", true, 1, "/exit"},
		{"/zzz", false, 0, ""},
		{"hello", false, 0, ""},
		{"/resume ", false, 0, ""},
		{"", false, 0, ""},
	}
	for _, c := range cases {
		tt.ta.SetValue(c.input)
		tt.refilterSlashItems()
		if got := tt.slashPopup.isVisible(); got != c.wantVisible {
			t.Errorf("input=%q visible=%v, want %v", c.input, got, c.wantVisible)
			continue
		}
		if !c.wantVisible {
			continue
		}
		if n := len(tt.slashPopup.items); n != c.wantCount {
			t.Errorf("input=%q items=%d, want %d", c.input, n, c.wantCount)
		}
		if sel, ok := tt.slashPopup.selectedCmd(); !ok || sel != c.wantFirst {
			t.Errorf("input=%q selected=%q (ok=%v), want %q", c.input, sel, ok, c.wantFirst)
		}
	}
}

func TestSlashPopupSetItemsResetsIndex(t *testing.T) {
	tt, _ := newSlashTestTUI()
	tt.ta.SetValue("/")
	tt.refilterSlashItems()
	tt.slashPopup.moveDown()
	tt.slashPopup.moveDown()
	if tt.slashPopup.index != 2 {
		t.Fatalf("index=%d, want 2", tt.slashPopup.index)
	}
	tt.ta.SetValue("/e")
	tt.refilterSlashItems()
	if tt.slashPopup.index != 0 {
		t.Errorf("index after refilter=%d, want 0", tt.slashPopup.index)
	}
	if sel, _ := tt.slashPopup.selectedCmd(); sel != "/exit" {
		t.Errorf("selected=%q, want /exit", sel)
	}
}

func TestSlashPopupEmptyListGuards(t *testing.T) {
	s := newSlashPopup()
	s.moveUp()
	s.moveDown()
	if _, ok := s.selectedCmd(); ok {
		t.Error("selectedCmd on empty popup should be ok=false")
	}
	s.setItems(nil)
	s.moveUp()
	s.moveDown()
	if _, ok := s.selectedCmd(); ok {
		t.Error("selectedCmd after setItems(nil) should be ok=false")
	}
}

func TestDispatchSlash(t *testing.T) {
	tt, e := newSlashTestTUI()

	if res := tt.dispatchSlash("/new"); !res.handled || res.cmd != nil {
		t.Errorf("/new handled=%v cmd=%v, want true/nil", res.handled, res.cmd)
	}
	if e.newConv != 1 {
		t.Errorf("NewConversation calls=%d, want 1", e.newConv)
	}
	if e.clear != 0 {
		t.Errorf("ClearRecords calls after /new=%d, want 0 (NewConversation clears internally)", e.clear)
	}

	if res := tt.dispatchSlash("/clear"); !res.handled || res.cmd != nil {
		t.Errorf("/clear handled=%v cmd=%v, want true/nil", res.handled, res.cmd)
	}
	if e.clear != 1 {
		t.Errorf("ClearRecords calls=%d, want 1", e.clear)
	}

	if res := tt.dispatchSlash("/resume"); !res.handled || res.cmd != nil {
		t.Errorf("/resume handled=%v cmd=%v, want true/nil", res.handled, res.cmd)
	}
	if tt.resume.isVisible() {
		t.Error("/resume with empty candidate list should not open the dialog")
	}

	if res := tt.dispatchSlash("/exit"); !res.handled || res.cmd == nil {
		t.Errorf("/exit handled=%v cmd=%v, want true/non-nil(tea.Quit)", res.handled, res.cmd)
	}
	if e.shutdown != 1 {
		t.Errorf("Shutdown calls=%d, want 1", e.shutdown)
	}

	res := tt.dispatchSlash("/goal investigate 10.0.0.1")
	if !res.handled || res.prompt != "investigate 10.0.0.1" {
		t.Errorf("/goal handled=%v prompt=%q, want true/objective", res.handled, res.prompt)
	}
	if e.goalObjective != "investigate 10.0.0.1" {
		t.Errorf("StartGoal objective=%q, want %q", e.goalObjective, "investigate 10.0.0.1")
	}

	res = tt.dispatchSlash("/goal")
	if !res.handled || res.prompt != "" || !res.keepInput {
		t.Errorf("/goal(empty) handled=%v prompt=%q keep=%v, want true/empty/true",
			res.handled, res.prompt, res.keepInput)
	}

	for _, in := range []string{"/bogus", "/resumeX", "/new2", "/goalkeeper", "hello", "/", ""} {
		if res := tt.dispatchSlash(in); res.handled {
			t.Errorf("dispatchSlash(%q) handled=true, want false", in)
		}
	}
}

func TestKeyHandlerGoalStartsAndSubmitsObjective(t *testing.T) {
	tt, e := newSlashTestTUI()
	tt.ta.SetValue("/goal investigate 10.0.0.1")

	m, _ := tt.keyMsgHandler(specialKey(tea.KeyEnter))
	tt = m.(*TUI)

	if e.goalObjective != "investigate 10.0.0.1" {
		t.Fatalf("StartGoal objective=%q, want %q", e.goalObjective, "investigate 10.0.0.1")
	}
	if e.submitted != "investigate 10.0.0.1" {
		t.Fatalf("submitted=%q, want objective", e.submitted)
	}
	if got := tt.ta.Value(); got != "" {
		t.Fatalf("textarea=%q, want empty after submit", got)
	}
}

func TestKeyHandlerGoalEmptyKeepsCommandInput(t *testing.T) {
	tt, e := newSlashTestTUI()
	tt.ta.SetValue("/goal")

	m, _ := tt.keyMsgHandler(specialKey(tea.KeyEnter))
	tt = m.(*TUI)

	if e.submitted != "" {
		t.Fatalf("empty /goal must not submit, got %q", e.submitted)
	}
	if got := tt.ta.Value(); got != "/goal" {
		t.Fatalf("textarea=%q, want /goal kept for completion", got)
	}
}

func TestSlashRegistryCoversDispatch(t *testing.T) {
	tt, _ := newSlashTestTUI()
	seen := map[string]bool{}
	for _, sc := range slashRegistry {
		if seen[sc.cmd] {
			t.Errorf("duplicate registry entry %q", sc.cmd)
		}
		seen[sc.cmd] = true
		if sc.run == nil {
			t.Errorf("registry entry %q has nil run", sc.cmd)
		}
		if sc.desc == "" {
			t.Errorf("registry entry %q has empty desc（浮层会是空白行）", sc.cmd)
		}
		if res := tt.dispatchSlash(sc.cmd); !res.handled {
			t.Errorf("registry entry %q not handled by dispatchSlash", sc.cmd)
		}
	}
	if len(seen) == 0 {
		t.Fatal("slashRegistry is empty — 浮层将永远打不开")
	}
}
