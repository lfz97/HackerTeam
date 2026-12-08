package engine

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	RecDelta   = "delta"
	RecMessage = "message"
	RecUser    = "user"
	RecSlash   = "slash"
	RecWarn    = "warn"
	RecError   = "error"
	RecSummary = "summary"
)

const (
	FatalPlain   = "plain"
	FatalError   = "error"
	FatalSuccess = "success"
	FatalExit    = "exit"
)

const (
	NoticeNone            = "none"
	NoticeNewConversation = "new_conversation"
	NoticeCancelled       = "cancelled"
	NoticeSuccess         = "success"
	NoticeWarning         = "warning"
	NoticeClear           = "cleared"
)

const (
	BootBooting      = "booting"
	BootConfigNeeded = "config"
	BootReady        = "ready"
)

// Fatal 表示进程不可恢复的终态错误描述。
type Fatal struct {
	Text    string `json:"text"`
	Style   string `json:"style"`
	WaitKey bool   `json:"waitKey"`
}

// RunState 表示引擎向 TUI 暴露的运行态快照。
type RunState struct {
	Running  bool   `json:"running"`
	Retrying bool   `json:"retrying"`
	Fatal    *Fatal `json:"fatal"`
}

// notice 表示带时间戳的通知栏槽位（TUI 侧按 SetAt 计算显示 TTL）。
type notice struct {
	Kind  string    `json:"kind"`
	Text  string    `json:"text"`
	SetAt time.Time `json:"setAt"`
}

// Version 返回单调递增的记录版本号，供 TUI 判断是否需要拉取刷新。
func (e *Engine) Version() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.version
}

// Records 返回全部 JSON 格式消息记录的拷贝。
func (e *Engine) Records() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.records...)
}

// RunStateJSON 在同一锁内聚合运行态与重试观察态并序列化为 JSON。
func (e *Engine) RunStateJSON() string {
	e.mu.Lock()
	rs := RunState{
		Running:  e.runState.Running,
		Retrying: e.retry.retrying,
		Fatal:    e.runState.Fatal,
	}
	e.mu.Unlock()
	b, err := json.Marshal(rs)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// NoticeJSON 返回当前通知栏槽位的 JSON 快照。
func (e *Engine) NoticeJSON() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	b, err := json.Marshal(e.notice)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// FirstStartupJSON 返回启动状态及首启配置预填快照的 JSON。
func (e *Engine) FirstStartupJSON() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	b, err := json.Marshal(struct {
		State  string            `json:"state"`
		Fields map[string]string `json:"fields,omitempty"`
	}{e.bootState, e.firstStartupFields})
	if err != nil {
		return `{"state":"` + e.bootState + `"}`
	}
	return string(b)
}

// StartupInfo 返回启动横幅信息行及就绪标志。
func (e *Engine) StartupInfo() ([]string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.startup, e.startupOK
}

// SubmitInput 在空闲时同步占位并异步启动一轮 turn，空输入或忙碌时返回 false。
func (e *Engine) SubmitInput(line string) bool {
	if strings.TrimSpace(line) == "" {
		return false
	}
	if !e.tryClaimRunning() {
		return false
	}
	// 须在占坑后同步重铸重试控制器，避免落入异步启动空窗的 Esc 写入旧控制器后被覆盖
	e.newTurnRetry()
	(*e).appendTyped(RecUser, line)
	// 同步生成并记录请求粒度 requestID，使提交后立即按 Esc 即可精准取消；错误重试沿用同一 ID
	reqID := uuid.NewString()
	(*e).setCurRequestID(reqID)
	go e.turn(line, reqID)
	return true
}

// Interrupt 向当前运行中的 turn 发送取消信号（空窗期由 cancelRequested 兜底），空闲时返回 false。
func (e *Engine) Interrupt() bool {
	e.mu.Lock()
	if !e.runState.Running {
		e.mu.Unlock()
		return false
	}
	// 无条件置位取消意图，即使 Cancel 取消 ctx 掐断完成事件也能兜底触发 NoticeCancelled
	e.retry.cancelRequested = true
	id := e.curRequestID
	e.mu.Unlock()

	if id != "" && (*e).AgentRunner_p != nil && (*(*e).AgentRunner_p).Runner != nil {
		(*(*e).AgentRunner_p).Runner.Cancel(id)
	}
	return true
}

// ResumeItem 表示会话恢复列表的单条候选信息。
type ResumeItem struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	UpdatedAt string `json:"updatedAt"`
	Current   bool   `json:"current"`
}
