package tui

import (
	"encoding/json"
	"time"
)

// EngineView 定义 TUI 对后端引擎的状态查询与操作接口。
type EngineView interface {
	Version() uint64
	Records() []string
	RunStateJSON() string
	NoticeJSON() string
	StartupInfo() ([]string, bool)
	SubmitInput(line string) bool
	Interrupt() bool
	NewConversation() bool            // running 时拒绝并返回 false
	ClearRecords() bool               // running 时拒绝并返回 false
	ListResumeItems() string          // 返回 /resume 候选 JSON
	CheckoutSession(id string) error  // 切换会话，失败时保留弹框可重选
	StartGoal(objective string) error // 启动目标，running 时拒绝
	FirstStartupJSON() string         // 返回 booting/config/ready 状态 JSON
	ApplyFirstStartupConfig(vals map[string]string) error
}

const noticeTTL = 4 * time.Second

// fetchRunState 拉取并解析运行状态快照，解析失败返回 false。
func (t *TUI) fetchRunState() (wireRunState, bool) {
	var rs wireRunState
	if err := json.Unmarshal([]byte(t.engine.RunStateJSON()), &rs); err != nil {
		return wireRunState{}, false
	}
	return rs, true
}

func (t *TUI) fetchStartupInfo() ([]string, bool) {
	return t.engine.StartupInfo()
}

func (t *TUI) fetchVersion() uint64 { return t.engine.Version() }

func (t *TUI) fetchRecords() []string { return t.engine.Records() }

// fetchNotice 在 TTL 内渲染临时通知，否则回落为按宽度裁剪的常驻提示。
func (t *TUI) fetchNotice(running bool, w int) string {
	var wn wireNotice
	if err := json.Unmarshal([]byte(t.engine.NoticeJSON()), &wn); err == nil {
		if setAt, err := time.Parse(time.RFC3339, wn.SetAt); err == nil &&
			wn.Kind != "none" && time.Since(setAt) < noticeTTL {
			return renderNotice(wn.Kind, wn.Text)
		}
	}
	return composeHint(running, w)
}

func (t *TUI) submitInput(line string) bool { return t.engine.SubmitInput(line) }

func (t *TUI) interrupt() bool { return t.engine.Interrupt() }

func (t *TUI) newConversation() bool { return t.engine.NewConversation() }

func (t *TUI) clearRecords() bool { return t.engine.ClearRecords() }

func (t *TUI) startGoal(objective string) error { return t.engine.StartGoal(objective) }

// openResume 拉取可恢复会话列表并打开弹框（空列表不打开）。
func (t *TUI) openResume() {
	var items []wireResumeItem
	if json.Unmarshal([]byte(t.engine.ListResumeItems()), &items) != nil {
		return
	}
	if len(items) == 0 {
		return
	}
	t.resume.setItems(items)
	t.resume.visible = true
}

// checkoutSession 切换目标会话，成功时重置折叠展开状态。
func (t *TUI) checkoutSession(id string) bool {
	if t.engine.CheckoutSession(id) == nil {
		t.resetExpand()
		return true
	}
	return false
}

// wireFirstStartup 描述首次启动状态及预填字段的 JSON 结构。
type wireFirstStartup struct {
	State  string            `json:"state"` // booting | config | ready
	Fields map[string]string `json:"fields,omitempty"`
}

// fetchFirstStartup 拉取并解析首次启动状态，解析失败返回 false。
func (t *TUI) fetchFirstStartup() (wireFirstStartup, bool) {
	var fs wireFirstStartup
	if err := json.Unmarshal([]byte(t.engine.FirstStartupJSON()), &fs); err != nil {
		return wireFirstStartup{}, false
	}
	return fs, true
}

func (t *TUI) submitFirstStartupConfig(vals map[string]string) error {
	return t.engine.ApplyFirstStartupConfig(vals)
}
