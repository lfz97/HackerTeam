package tui

import (
	"encoding/json"
)

// wireFatal 描述引擎终态退出信息。
type wireFatal struct {
	Text    string `json:"text"`
	Style   string `json:"style"` // plain | error | success | exit
	WaitKey bool   `json:"waitKey"`
}

// wireRunState 描述引擎运行状态快照。
type wireRunState struct {
	Running  bool       `json:"running"`
	Retrying bool       `json:"retrying"`
	Fatal    *wireFatal `json:"fatal"`
}

// wireNotice 描述底部通知栏槽位快照。
type wireNotice struct {
	Kind  string `json:"kind"` // none | new_conversation | cancelled | success | warning
	Text  string `json:"text"`
	SetAt string `json:"setAt"` // RFC3339
}

// wireResumeItem 描述 /resume 会话恢复弹框条目。
type wireResumeItem struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updatedAt"`
	Current   bool   `json:"current"`
}

// wireRecord 描述单条引擎消息日志（delta/message 使用 Msg，边界类型使用 Text）。
type wireRecord struct {
	Type string          `json:"type"`
	Msg  json.RawMessage `json:"msg,omitempty"`
	Text string          `json:"text,omitempty"`
}

// wireToolCall 暂存待与结果配对的工具调用信息。
type wireToolCall struct {
	name string
	args string
}

// frameMsg 携带一帧已渲染的视图状态从 pull 链送入 Update。
type frameMsg struct {
	view      string
	spans     []blockSpan
	expandVer uint64 // 视图重组起点的展开状态版本，用于过滤过期锚点
	todo      string
	notice    string
	running   bool
	fatal     *wireFatal
	bootField map[string]string // 非 nil 时一次性触发首次启动配置页
}

// pullSkipMsg 用于在坏帧解析失败时触发 Update 续链，避免返回 nil 导致拉取链静默中断。
type pullSkipMsg struct{}
