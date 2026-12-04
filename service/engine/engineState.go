package engine

// engineState.go 可观察状态的内部写侧 + turn 生命周期状态机 + retry 引擎级锁入口。
// 读侧 UI 契约（wire schema / pull getter / SubmitInput / Interrupt）在 uistate.go；
// 本文件是它们的成对写侧与引擎内部状态机，全部读写经 e.mu 守护。
// 消息日志每条一行 JSON，schema 见 uistate.go；引擎只透传原始 message，渲染归 UI。

import (
	"encoding/json"
	"strings"
	"time"

	"HackerTeam/service/engine/config"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

// ── 消息日志写入侧 ─────────────────────────────────────────

// 清空记录。必须递增 version：TUI 按 version != seenVersion 决定是否重组视图，
// 只清 records 不 bump，聊天区不会刷新。
func (e *Engine) clearRecords() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.records = []string{}
	e.version++
}

// appendRecord 追加一条已序列化的 JSON 记录（引擎内部写入口）。
func (e *Engine) appendRecord(rawJSON string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.records = append(e.records, rawJSON)
	e.version++
}

// appendTyped 追加一条 {"type":typ,"text":...} 形状的记录（引擎内部文本事件用）。
func (e *Engine) appendTyped(typ, text string) {
	b, err := json.Marshal(struct {
		Type string `json:"type"`
		Text string `json:"text,omitempty"`
	}{typ, text})
	if err != nil {
		return // 纯 string 字段不会失败，防御性兜底
	}
	e.appendRecord(string(b))
}

// AppendSummary 追加一条摘要提示（session.summarySink 消费方小接口的实现）。
func (e *Engine) AppendSummary(text string) { e.appendTyped(RecSummary, text) }

// AppendRecordJSON 追加一条已序列化的 JSON 记录（emitChoice 的透传序列化产物走这里）。
func (e *Engine) AppendRecordJSON(raw string) { e.appendRecord(raw) }

// wireRecord 消息记录的 JSON 形状：type 承载消息类型，msg 为框架 message 原样。
type wireRecord struct {
	Type string         `json:"type"`
	Msg  *model.Message `json:"msg,omitempty"`
}

func wireMsg(typ string, m model.Message) string {
	b, err := json.Marshal(wireRecord{Type: typ, Msg: &m})
	if err != nil {
		return "" // 纯 string/json 字段的 message 不会 marshal 失败，防御性兜底
	}
	return string(b)
}

// isHiddenUserRecord 判断一条 user 消息是否应排除出 UI 记录。
//
// 引擎会往同一轮 run 里插入自己构造的 user 消息（目前是 view 的图片消息：
// 正文是标记文本，ContentParts 是图片字节）。它们不是用户说的话，模型侧照常
// 收到完整消息，但 UI 侧不能当作用户输入画出来——否则 TUI 会凭空多出一个
// user 块，恢复会话时还会再冒一条。emitChoice（实时事件）与 replayEvent
// （会话重放）是仅有的两条记录入口，统一经此判定，不要各写一份条件。
func isHiddenUserRecord(msg model.Message) bool {
	return msg.Role == model.RoleUser && IsViewMarker(msg.Content)
}

// emitChoice 把框架 Response choice 透传序列化进消息日志，增量/完整靠 type 字段区分，
// 怎么渲染是 UI 的事。ShowReasoning=false 时剥掉 reasoning_content；空增量/空定稿不入日志。
func (e *Engine) emitChoice(choice model.Choice, isPartial bool) {
	if isHiddenUserRecord(choice.Message) {
		return
	}
	showReasoning := e.config.snapshot().Model.ShowReasoning
	if (*(*e).AgentRunner_p).Stream {
		d := choice.Delta
		if !showReasoning {
			d.ReasoningContent = ""
		}
		if d.Content != "" || d.ReasoningContent != "" || len(d.ToolCalls) != 0 || d.Role == "tool" {
			e.AppendRecordJSON(wireMsg("delta", d))
		}
	}
	if !isPartial {
		m := choice.Message
		if !showReasoning {
			m.ReasoningContent = ""
		}
		if strings.TrimSpace(m.Content) != "" || len(m.ToolCalls) != 0 || m.Role == "tool" {
			e.AppendRecordJSON(wireMsg("message", m))
		}
	}
}

// ── 可观察槽位写入侧 ─────────────────────────────────────

// setRunning 标记 agent 是否在运行（指示器/提示条/Esc 行为的依据）。
// 生产路径的置位/复位走 tryClaimRunning/endTurn（单临界区成对操作），
// 本方法保留给测试直接模拟忙碌态。
func (e *Engine) setRunning(running bool) {
	e.mu.Lock()
	e.runState.Running = running
	e.mu.Unlock()
}

// setFatal 设置进程终态（TUI 轮询 runState.Fatal 渲染终态屏，waitKey 决定
// 是否等待按键后退出）。当前唯一运行期调用点是 ApplyFirstStartupConfig
// 的 flush 失败（启动链路的错误走返回值，不进此状态）。
func (e *Engine) setFatal(style, text string, waitKey bool) {
	e.mu.Lock()
	e.runState.Fatal = &Fatal{Text: text, Style: style, WaitKey: waitKey}
	e.mu.Unlock()
}

// parkWithFatal 已删除：唯一调用点 LoadConfig 改为软失败（沿用上一代配置+
// 告警，见 init.go）。goroutine 永久驻留会让 turn 永不结束、输入永久拒绝——
// 对话以整个进程退出收场，比"本轮降级跑在旧配置上"代价大一个量级。
// TUI 运行期的致命路径只剩 ApplyFirstStartupConfig 的 flush 失败：
// setFatal + return（不驻留，TUI 渲染终态），无需 park 形态。

// SetTodoText 更新清单文本（满足 status.go 的 todoTextSink 消费方小接口）。
// ⚠️ 空串也必须写入：清单全部完成后框架会返回 ""，消费端靠空串把清单栏塌回 0 行。
func (e *Engine) SetTodoText(text string) {
	e.mu.Lock()
	e.todoText = text
	e.mu.Unlock()
}

// setNotice 写入通知栏槽位（瞬时通知；文案原样存储，配色由消费端按 kind 决定）。
func (e *Engine) setNotice(kind, text string) {
	e.mu.Lock()
	e.notice = notice{Kind: kind, Text: text, SetAt: time.Now()}
	e.mu.Unlock()
}

// setBootState 推进启动状态，并成对写入配置页预填值快照（nil = 清除）。
// bootState 与 firstStartupFields 是同一可观察状态的两个字段，FirstStartupJSON
// （TUI pull goroutine，逐帧）在同一个临界区里成对读取——写入也必须在同一
// 临界区成对完成，否则读取方会看到"状态已切换而快照未就绪/未清除"的中间态。
// 所有对这两个字段的写都走这里；在别处裸写即数据竞争。
func (e *Engine) setBootState(state string, fields map[string]string) {
	e.mu.Lock()
	e.firstStartupFields = fields
	e.bootState = state
	e.mu.Unlock()
}

// templateModelFields 快照模板 model 块为配置页预填值（纯函数）。
// 在进入 config 态前调用并经 setBootState 定格；键集与 engineCore.go 的
// modelFormKeys（提交侧白名单）成对，增删字段需两处同步。
// 配置通过 configStore 发布快照，调用方按值接收 model 配置。
func templateModelFields(m config.Model) map[string]string {
	return map[string]string{
		"model":   m.Model,
		"baseurl": m.BaseURL,
		"apikey":  m.APIKey,
		"apitype": m.APIType,
	}
}

// bootStateSnapshot 已删除：唯一调用方是原 agentLoop 的横幅 gate，
// 横幅改由 Init 就绪尾段直接组装（先于 BootReady 写入），gate 不复存在。

// setStartupInfo 就绪启动横幅信息行（引擎 init 完成后的第一轮调用）。
func (e *Engine) setStartupInfo(lines []string) {
	e.mu.Lock()
	e.startup = lines
	e.startupOK = true
	e.mu.Unlock()
}

// ── turn 生命周期状态机（curRequestID / cancelRequested / running 的唯一入口）──

// tryClaimRunning 原子地"查忙+占坑"：check-then-set 收在同一临界区，
// SubmitInput 的提交门因此无竞态（调用方仅 TUI 单事件循环，这里仍收敛成
// 原子操作——防御未来出现第二调用方）。
func (e *Engine) tryClaimRunning() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.runState.Running {
		return false
	}
	e.runState.Running = true
	return true
}

// endTurn 收尾 turn：清 retry 瞬态（防 idle 期残留 retrying 的错误显示）并复位
// running，同一临界区。跨轮泄漏已由 SubmitInput 的每轮重铸根除，这里的同临界区
// 是防御深度（重铸前若有任何直写路径残留，收尾清场兜底）。
func (e *Engine) endTurn() {
	e.mu.Lock()
	e.retry.resetTransient()
	e.runState.Running = false
	e.mu.Unlock()
}

// consumeCancelRequested 读取并清除取消意图（退避 tick、Run 边界、turn
// 成功收尾三个消费点共用；读即清）。
func (e *Engine) consumeCancelRequested() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	requested := e.retry.cancelRequested
	e.retry.cancelRequested = false
	return requested
}

// ── retry 状态的引擎级锁入口（结构体方法不自带锁，理由见 retry_controller.go）──

// newTurnRetry 重铸本轮重试控制器：策略取默认值，一切状态归零。
// 调用点仅 SubmitInput（占坑后同步执行，理由见其注释）。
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

// setCurRequestID 记账当前请求的 requestID（请求粒度，错误重试沿用）。
// 同步写 RequestId：HackerTeam 保留的请求级追踪标签与中断目标始终一致。
func (e *Engine) setCurRequestID(id string) {
	e.mu.Lock()
	e.curRequestID = id
	e.RequestId = id
	e.mu.Unlock()
}

// curRequestIDSnapshot 读取当前 turn 的 requestID。steer 投递需要它作为
// runner.EnqueueUserMessage 的目标 run；没有活跃 run 时返回空串。
func (e *Engine) curRequestIDSnapshot() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.curRequestID
}

// isRunning 是否有对话在跑（turn 内/重试中）。命令类接口据此拒绝并发操作。
func (e *Engine) isRunning() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.runState.Running
}
