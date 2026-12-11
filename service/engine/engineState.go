package engine

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"HackerTeam/service/engine/config"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

// clearRecords 清空记录并递增 version，触发 TUI 刷新视图。
func (e *Engine) clearRecords() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.records = []string{}
	e.version++
}

// appendRecord 追加已序列化的 JSON 记录并递增 version。
func (e *Engine) appendRecord(rawJSON string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.records = append(e.records, rawJSON)
	e.version++
}

// appendTyped 追加带 type 与 text 字段的事件记录。
func (e *Engine) appendTyped(typ, text string) {
	b, err := json.Marshal(struct {
		Type string `json:"type"`
		Text string `json:"text,omitempty"`
	}{typ, text})
	if err != nil {
		return
	}
	e.appendRecord(string(b))
}

func (e *Engine) AppendSummary(text string) { e.appendTyped(RecSummary, text) }

// wireRecord 定义透传给 UI 的消息记录 JSON 结构。
type wireRecord struct {
	Type string         `json:"type"`
	Msg  *model.Message `json:"msg,omitempty"`
}

func wireMsg(typ string, m model.Message) string {
	b, err := json.Marshal(wireRecord{Type: typ, Msg: &m})
	if err != nil {
		return ""
	}
	return string(b)
}

// isHiddenUserRecord 判断是否应从 UI 日志与重放中隐藏（仅匹配引擎注入的看图标记 user 消息）。
func isHiddenUserRecord(msg model.Message) bool {
	return msg.Role == model.RoleUser && IsViewMarker(msg.Content)
}

// emitChoice 将模型输出 choice 按配置过滤推理字段后写入消息日志。
func (e *Engine) emitChoice(choice model.Choice, isPartial bool) {
	if isHiddenUserRecord(choice.Message) {
		return
	}
	var showReasoning, stream bool
	if cfg := e.config.snapshot(); cfg != nil {
		showReasoning = cfg.Model.ShowReasoning
		stream = cfg.Model.Stream
	}
	if stream {
		d := choice.Delta
		if !showReasoning {
			d.ReasoningContent = ""
		}
		if d.Content != "" || d.ReasoningContent != "" || len(d.ToolCalls) != 0 || d.Role == "tool" {
			e.appendRecord(wireMsg(RecDelta, d))
		}
	}
	if !isPartial {
		m := choice.Message
		if !showReasoning {
			m.ReasoningContent = ""
		}
		if strings.TrimSpace(m.Content) != "" || len(m.ToolCalls) != 0 || m.Role == "tool" {
			e.appendRecord(wireMsg(RecMessage, m))
		}
	}
}

// discardTrailingDeltas 移除尾部尚未定稿的流式 delta 记录（用于在途后台回复被拦截时回滚预览输出）。
func (e *Engine) discardTrailingDeltas() {
	e.mu.Lock()
	defer e.mu.Unlock()
	trimmed := len(e.records)
	for trimmed > 0 {
		var rec struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal([]byte(e.records[trimmed-1]), &rec); err != nil || rec.Type != RecDelta {
			break
		}
		trimmed--
	}
	if trimmed == len(e.records) {
		return
	}
	e.records = e.records[:trimmed]
	e.version++
}

// setFatal 设置进程终态供 TUI 渲染（仅用于不可恢复的运行期错误）。
func (e *Engine) setFatal(text string) {
	e.mu.Lock()
	e.runState.Fatal = &Fatal{Text: text}
	e.mu.Unlock()
}

// setNotice 更新瞬时通知槽位。
func (e *Engine) setNotice(kind, text string) {
	e.setNoticeWithSource(kind, "", text)
}

// setNoticeWithSource 更新瞬时通知槽位并记录来源，供 clearNoticeBySource 定向清除。
func (e *Engine) setNoticeWithSource(kind, source, text string) {
	e.mu.Lock()
	e.notice = notice{Kind: kind, Source: source, Text: text, SetAt: time.Now()}
	e.mu.Unlock()
}

// clearNoticeBySource 仅清除指定来源的通知，避免误清其它来源（如取消提示）。
func (e *Engine) clearNoticeBySource(source string) {
	e.mu.Lock()
	if e.notice.Source == source {
		e.notice = notice{Kind: NoticeNone, SetAt: time.Now()}
	}
	e.mu.Unlock()
}

// setBootState 在同一锁内成对写入启动状态与配置页预填快照，防止读取端看到中间态。
func (e *Engine) setBootState(state string, fields map[string]string) {
	e.mu.Lock()
	e.firstStartupFields = fields
	e.bootState = state
	e.mu.Unlock()
}

// templateModelFields 提取模型配置预填快照，键集须与 modelFormKeys 保持一致。
func templateModelFields(m config.Model) map[string]string {
	return map[string]string{
		"model":   m.Model,
		"baseurl": m.BaseURL,
		"apikey":  m.APIKey,
		"apitype": m.APIType,
	}
}

// setStartupInfo 写入启动横幅信息并标记就绪。
func (e *Engine) setStartupInfo(lines []string) {
	e.mu.Lock()
	e.startup = lines
	e.startupOK = true
	e.mu.Unlock()
}

// tryClaimRunning 原子检查并占用运行态标志。
func (e *Engine) tryClaimRunning() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.runState.Running {
		return false
	}
	e.runState.Running = true
	return true
}

// beginTurn 原子占用运行态槽位并把 turn goroutine 登记到 WaitGroup。
// shuttingDown 置位后拒绝新 turn，保证 Shutdown 的 Wait 不会再遇到 Add。
func (e *Engine) beginTurn() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.shuttingDown || e.runState.Running {
		return false
	}
	e.runState.Running = true
	e.turnWG.Add(1)
	return true
}

// endTurn 在同一临界区内复位运行标志并清理 retry 瞬态。
func (e *Engine) endTurn() {
	e.mu.Lock()
	e.retry.resetTransient()
	e.runState.Running = false
	e.mu.Unlock()
}

// consumeCancelRequested 读取并清除取消意图标志。
func (e *Engine) consumeCancelRequested() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	requested := e.retry.cancelRequested
	e.retry.cancelRequested = false
	return requested
}

// newTurnRetry 初始化本轮全新的重试控制器。
func (e *Engine) newTurnRetry() {
	e.mu.Lock()
	e.retry = newRetryController(defaultErrorMaxTimes, defaultErrorSleepGap)
	e.mu.Unlock()
}

func (e *Engine) retryFail() (n int, exhausted bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.retry.fail()
}

func (e *Engine) retryRecharge() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.retry.recharge()
}

func (e *Engine) retryBackoff() time.Duration {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.retry.backoff()
}

func (e *Engine) retryLimit() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.retry.limit()
}

// setCurRequestID 更新当前 turn 的请求 ID。
func (e *Engine) setCurRequestID(id string) {
	e.mu.Lock()
	e.curRequestID = id
	e.mu.Unlock()
}

// setRunCancel 记录当前 turn 的上下文取消函数，供 Interrupt/Shutdown 主动中断。
func (e *Engine) setRunCancel(cancel context.CancelFunc) {
	e.mu.Lock()
	e.runCancel = cancel
	e.mu.Unlock()
}

// clearRunCancel 在 turn 收尾时清空取消函数，避免后续误取消已结束的轮次。
func (e *Engine) clearRunCancel() {
	e.mu.Lock()
	e.runCancel = nil
	e.mu.Unlock()
}

// curRequestIDSnapshot 返回当前 turn 的请求 ID（供 steer 投递定位活跃 run）。
func (e *Engine) curRequestIDSnapshot() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.curRequestID
}

func (e *Engine) isRunning() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.runState.Running
}
