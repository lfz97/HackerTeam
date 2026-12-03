package engine

// 引擎对上层 UI 暴露的可观察状态与方法（pull + JSON 契约）——只放读侧与消费端操作。
// 内部写侧（记录写入/槽位 setter/emitChoice）、turn 生命周期与 retry 锁入口见 engineState.go。
// 上下游零 import：跨界只有 stdlib 类型与 JSON 文本，schema 自描述（type/style/kind 字段）。
// 消息日志每条一行 JSON：{"type":"delta"|"message","msg":框架 model.Message 原样}，
// 或 {"type":"user"|"slash"|"warn"|"error"|"summary","text":"..."}；引擎只透传原始 message，渲染归 UI。

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
)

// 记录 type 字段取值。
const (
	RecDelta   = "delta"   // 流式增量（msg=框架 message）
	RecMessage = "message" // 完整消息（msg=框架 message）
	RecUser    = "user"
	RecSlash   = "slash"
	RecWarn    = "warn"
	RecError   = "error"
	RecSummary = "summary"
)

// 终态 style 字段取值。
const (
	FatalPlain   = "plain"
	FatalError   = "error"
	FatalSuccess = "success"
	FatalExit    = "exit"
)

// 通知 kind 字段取值。
const (
	NoticeNone            = "none"
	NoticeNewConversation = "new_conversation"
	NoticeCancelled       = "cancelled"
	NoticeSuccess         = "success"
	NoticeWarning         = "warning"
	NoticeClear           = "cleared"
)

// 引擎启动状态（FirstStartupJSON 的 state 字段取值）。
const (
	BootBooting      = "booting" //bootstrap 检查/装配未完成，消费端继续等下一帧
	BootConfigNeeded = "config"  //首次启动：等待 TUI 配置页提交模型配置
	BootReady        = "ready"   //正常状态：配置就绪（首次提交完成或非首次启动）
)

// Fatal 进程终态（RunStateJSON 里 fatal 对象的形状）。
type Fatal struct {
	Text    string `json:"text"`
	Style   string `json:"style"`   // FatalXxx 常量
	WaitKey bool   `json:"waitKey"` // true=渲染后等用户按任意键再退出
}

// RunState 运行状态快照（幂等，last-write-wins）。
type RunState struct {
	Running  bool   `json:"running"`
	Retrying bool   `json:"retrying"` // 退避/重试阶段（观察态，TUI 可显示"重试中"）
	Fatal    *Fatal `json:"fatal"`    // 非 nil 表示进程应结束
}

// notice 通知栏槽位内容。SetAt 供消费端计算 TTL（旧契约 4s，语义不变）。
type notice struct {
	Kind  string    `json:"kind"`
	Text  string    `json:"text"`
	SetAt time.Time `json:"setAt"`
}

// ── 消息日志 ─────────────────────────────────────────────

// Version 返回全局单调版本号：任何记录追加都会 +1。
// 消费端每帧比对版本号，有变化才拉取增量——空闲时零成本。
func (e *Engine) Version() uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.version
}

// Records 返回全部消息日志记录（每条一行 JSON，按写入顺序）。
func (e *Engine) Records() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.records...)
}

// ── 运行状态 ─────────────────────────────────────────────

// RunStateJSON 返回运行状态快照 JSON（{"running":bool,"retrying":bool,"fatal":{...}|null}）。
// retrying 从 retry 控制器合并（同一临界区，避免与 fail/recharge 竞争）。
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

// ── todo 清单 ────────────────────────────────────────────

// TodoText 返回当前清单文本（多行纯文本，空串=无清单）。
func (e *Engine) TodoText() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.todoText
}

// ── 通知栏槽位 ───────────────────────────────────────────

// NoticeJSON 返回通知栏槽位快照 JSON（{"kind","text","setAt":RFC3339}）。
func (e *Engine) NoticeJSON() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	b, err := json.Marshal(e.notice)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// ── 首次启动状态 ──────────────────────────────────────────

// FirstStartupJSON 返回首次启动状态快照 JSON：
// {"state":"booting"|"config"|"ready","fields":{"model":...}}。
// fields 仅在 state=config 时携带（模板 model 块的预填值）。
// 消费端（TUI）每帧拉取，state 离开 booting 即可停止拉取。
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

// ── 静态数据 ─────────────────────────────────────────────

// StartupInfo 返回启动横幅信息行；引擎尚未就绪时第二返回值为 false，
// 消费端应等下一帧再拉（横幅只在数据齐了之后出现一次）。
func (e *Engine) StartupInfo() ([]string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.startup, e.startupOK
}

// ── 消费端 → 引擎 ────────────────────────────────────────

// SubmitInput 提交一行用户输入：空闲则同步占坑并异步发起一轮 turn（直通 runner）；
// 忙碌（turn 进行中，含重试退避）返回 false，消费端（TUI）应保留输入框内容。
// 空输入同样返回 false（拒绝）：TUI 侧已挡空（handler.go），此处是防御；
// 不充值预算——错误预算的充值语义只有两源（真实用户输入、流式健康证据），
// 意外的空提交不是任何证据，静默充值会让耗尽的预算假装健康。
// 占坑必须同步发生在 go turn 之前：engine 侧标志位是唯一的提交门——runner 的
// 注册表要等 Run 深处 registerRun 才落账（实测注册前窗口 <3ms，见
// window_measure_test.go），靠查 runner 判忙存在双放行窗口。
// 斜杠命令不经过这里：语义与注册表在前端（service/tui/commands.go），后端只暴露能力接口。
func (e *Engine) SubmitInput(line string) bool {
	if strings.TrimSpace(line) == "" {
		return false //空输入拒绝：占坑/充值/turn 一概不发生
	}
	if !e.tryClaimRunning() {
		return false
	}
	// 每轮重铸重试控制器：构造期不注入、跨轮零残留（streak/观察态/取消意图
	// 全部归零）。必须与占坑同序同步执行——重铸若发生在 turn 内（异步），
	// 落在"占坑完成→重铸完成"间隙的 Esc 会写在旧控制器上被重铸丢弃。
	// 与 Interrupt 同在 TUI 事件循环（单 goroutine），此处不存在交错。
	e.newTurnRetry()
	// 注：原"用户输入充值预算"随每轮重铸消解——新控制器 streak 本就归零；
	// 预算充值语义只剩轮内一源（agentRunOnce 的流式健康证据）。
	(*e).appendTyped(RecUser, line)
	// requestID 请求粒度，调用方铸造：一次用户请求一个 ID，错误重试沿用
	// （见 turn 注释），事件流/Langfuse 可整轮归因。同步铸好并记账——
	// Interrupt 从提交时刻起就有可 Cancel 的目标，不依赖 turn 的起跑时序。
	// HackerTeam 的 RequestId 字段继续承载这个请求级追踪标签（区别于 HyperBot
	// v3 删除该字段）：每次提交刷新，经 agent.WithRequestID 盖进本轮每条事件。
	reqID := uuid.NewString()
	(*e).setCurRequestID(reqID)
	go e.turn(line, reqID)
	return true
}

// Interrupt 提交一次中断（前端 Esc 时调用）。两级生效：
//  1. runner.Cancel(curRequestID)——run 已注册（绝大多数时刻），框架内传播取消；
//  2. retry.cancelRequested 取消意图——Esc 落在 runner 注册表空窗（注册前
//     窗口或重试退避间隙，Cancel 查不到）时由退避 tick / Run 边界 / turn
//     成功收尾消费（消费点分析见 retry_controller.go）。
//
// 非运行期返回 false 可安全忽略。返回值语义是"信号已接收"，不是"已停止"——
// 停止判定只认 TUI 帧拉取的 running 状态（Esc 丢失于空窗时指示器继续转，
// 用户再按一次即命中已注册的 run，无需显式重试逻辑）。
// cancelRequested 无条件置位（不以 retrying 做门槛）：主动取消的完成事件
// 投递会被已取消 ctx 掐断，NoticeCancelled 兜底链全靠此标志（见 turn 注释）。
func (e *Engine) Interrupt() bool {
	e.mu.Lock()
	if !e.runState.Running {
		e.mu.Unlock()
		return false
	}
	e.retry.cancelRequested = true
	id := e.curRequestID
	e.mu.Unlock()

	if id != "" && (*e).AgentRunner_p != nil && (*(*e).AgentRunner_p).Runner != nil {
		(*(*e).AgentRunner_p).Runner.Cancel(id) //注册表命中则立即生效；miss 交给取消意图
	}
	return true
}

// ── 会话恢复弹框 ──────────────────────────────────────────

// ResumeItem 会话恢复候选列表的一行（JSON 形状，消费端见 service/tui）。
// 数据经 ListResumeItems 同步拉取，引擎不持有弹框 UI 状态。
type ResumeItem struct {
	ID        string `json:"id"`
	Title     string `json:"title"`     // 会话内首条用户输入（截断）
	UpdatedAt string `json:"updatedAt"` // 已格式化 "01-02 15:04"
	Current   bool   `json:"current"`   // 是否当前会话
}
