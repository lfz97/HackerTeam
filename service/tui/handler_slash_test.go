package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

func printKey(ch rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: ch, Text: string(ch)} }

func specialKey(code rune) tea.KeyPressMsg { return tea.KeyPressMsg{Code: code} }

func ctrlKey(ch rune) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: ch, Mod: tea.ModCtrl}
}

func press(t *testing.T, tt *TUI, keys ...tea.KeyPressMsg) *TUI {
	t.Helper()
	for _, k := range keys {
		m, _ := tt.keyMsgHandler(k)
		tt, _ = m.(*TUI)
	}
	return tt
}

func TestKeyHandlerSlashPopupTracksInput(t *testing.T) {
	tt, _ := newSlashTestTUI()

	tt = press(t, tt, printKey('/'))
	if !tt.slashPopup.isVisible() {
		t.Fatalf("after '/': popup not visible")
	}
	if n := len(tt.slashPopup.items); n != len(slashRegistry) {
		t.Errorf("after '/': items=%d, want %d (full list)", n, len(slashRegistry))
	}
	if got := tt.ta.Value(); got != "/" {
		t.Errorf("after '/': textarea=%q, want %q（按键必须转发给 textarea）", got, "/")
	}

	tt = press(t, tt, printKey('r'))
	if got := tt.ta.Value(); got != "/r" {
		t.Errorf("after '/r': textarea=%q, want %q", got, "/r")
	}
	if !tt.slashPopup.isVisible() {
		t.Fatalf("after '/r': popup not visible")
	}
	if n := len(tt.slashPopup.items); n != 1 {
		t.Errorf("after '/r': items=%d, want 1（清单没跟着输入重算）", n)
	}
	if sel, _ := tt.slashPopup.selectedCmd(); sel != "/resume" {
		t.Errorf("after '/r': selected=%q, want /resume", sel)
	}

	tt = press(t, tt, specialKey(tea.KeyBackspace))
	if got := tt.ta.Value(); got != "/" {
		t.Fatalf("after backspace: textarea=%q, want %q", got, "/")
	}
	if n := len(tt.slashPopup.items); n != len(slashRegistry) {
		t.Errorf("after backspace: items=%d, want %d", n, len(slashRegistry))
	}

	tt = press(t, tt, printKey('z'), printKey('z'))
	if tt.slashPopup.isVisible() {
		t.Error("after '/zz': popup should be hidden (no match)")
	}
}

func TestKeyHandlerPopupDismissAndCompletion(t *testing.T) {
	tt, _ := newSlashTestTUI()

	tt = press(t, tt, printKey('/'), printKey('r'), printKey('e'))
	if !tt.slashPopup.isVisible() {
		t.Fatalf("popup should be visible for '/re'")
	}

	tt = press(t, tt, specialKey(tea.KeyEsc))
	if tt.slashPopup.isVisible() {
		t.Error("esc should hide the popup")
	}
	if got := tt.ta.Value(); got != "/re" {
		t.Errorf("esc should keep the textarea content, got %q", got)
	}

	// esc 仅隐藏浮层，输入可打印字符会再次触发前缀过滤弹出
	tt = press(t, tt, printKey('s'))
	if !tt.slashPopup.isVisible() {
		t.Error("known wart: a printable key re-opens the popup while the token is still in the box")
	}

	tt = press(t, tt, specialKey(tea.KeyEnter))
	if got := tt.ta.Value(); got != "/resume " {
		t.Errorf("enter completion: textarea=%q, want %q", got, "/resume ")
	}
	if tt.slashPopup.isVisible() {
		t.Error("enter completion should hide the popup")
	}

	// 补全仅写入命令，需二次 enter 才触发分发
	tt = press(t, tt, specialKey(tea.KeyEnter))
	if got := tt.ta.Value(); got != "" {
		t.Errorf("second enter should dispatch and reset the textarea, got %q", got)
	}
}

func TestKeyHandlerPlainChatKeepsPopupClosed(t *testing.T) {
	tt, e := newSlashTestTUI()

	tt = press(t, tt, printKey('h'), printKey('i'))
	if tt.slashPopup.isVisible() {
		t.Error("plain chat must not open the popup")
	}
	if got := tt.ta.Value(); got != "hi" {
		t.Errorf("textarea=%q, want %q", got, "hi")
	}

	tt = press(t, tt, specialKey(tea.KeyEnter))
	if e.submitted != "hi" {
		t.Errorf("submitted=%q, want %q", e.submitted, "hi")
	}
	if got := tt.ta.Value(); got != "" {
		t.Errorf("textarea should reset after submit, got %q", got)
	}
}

func TestKeyHandlerCtrlKIsGone(t *testing.T) {
	tt, _ := newSlashTestTUI()
	tt = press(t, tt, ctrlKey('k'))
	if tt.slashPopup.isVisible() {
		t.Error("ctrl+k must no longer open the popup")
	}
}

func TestKeyHandlerCtrlCWhilePopupOpen(t *testing.T) {
	tt, _ := newSlashTestTUI()
	tt = press(t, tt, printKey('/'))

	_, cmd := tt.keyMsgHandler(ctrlKey('c'))
	if cmd != nil {
		t.Errorf("ctrl+c with popup open returned a cmd (%v), want nil（known wart: 只关浮层）", cmd)
	}
	if tt.slashPopup.isVisible() {
		t.Error("ctrl+c with popup open should at least close the popup")
	}

	if _, cmd := tt.keyMsgHandler(ctrlKey('c')); cmd == nil {
		t.Error("ctrl+c with popup closed should return tea.Quit")
	}
}
