package tui

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

const (
	pullInterval    = 30 * time.Millisecond  // 状态轮询及通知 TTL 检查周期
	composeInterval = 100 * time.Millisecond // 流式重组最小节流间隔
)

// pullState 保存 pull 链的私有状态（仅由串行 pullCmd goroutine 读写，无并发）。
type pullState struct {
	seenVersion   uint64
	pending       bool
	lastCompose   time.Time
	composedWidth int // 0 表示尚未排版，变化时强制重组
	bannerLines   []string
	banner        string
	bannerDone    bool
	bootDone      bool // 离开 booting 后置 true 停止轮询
	lastFatal     *wireFatal
	view          string
	spans         []blockSpan
	todo          string
	expandVer     uint64
	width         int
}

func newPullState() *pullState {
	return &pullState{}
}

// pullCmd 启动一次定时拉取并返回帧消息（回调绝不能返回 nil，坏帧返回 pullSkipMsg 保活）。
func (t *TUI) pullCmd() tea.Cmd {
	// 在事件循环侧捕获宽度快照传入闭包，避免在 cmd goroutine 中读取 model
	w := max(0, t.componentWidth())
	return tea.Tick(pullInterval, func(time.Time) tea.Msg {
		if frame, ok := t.pullOnce(w); ok {
			return frameMsg(frame)
		}
		return pullSkipMsg{}
	})
}

// pullOnce 拉取引擎状态并按需重组视图，RunStateJSON 解析失败时返回 false。
func (t *TUI) pullOnce(w int) (frameMsg, bool) {
	st := t.pull
	st.width = w

	// 点击切换折叠时绕过节流
	if t.forceCompose.CompareAndSwap(true, false) {
		st.pending = true
		st.lastCompose = time.Time{}
	}

	rs, ok := t.fetchRunState()
	if !ok {
		return frameMsg{}, false
	}

	if !st.bannerDone && w > 0 {
		if lines, ok := t.fetchStartupInfo(); ok {
			st.bannerDone = true
			st.bannerLines = lines
			st.banner = composeBanner(lines, w)
			st.pending = true
		}
	}

	if ver := t.fetchVersion(); ver != st.seenVersion {
		st.seenVersion = ver
		st.pending = true
	}
	// fatal 不递增日志版本，需显式触发一次重组
	if rs.Fatal != nil && (st.lastFatal == nil || *rs.Fatal != *st.lastFatal) {
		st.lastFatal = rs.Fatal
		st.pending = true
	}
	// 宽度变化时强制重排视图与横幅（绕过节流）
	widthChanged := st.composedWidth != w && w > 0
	if widthChanged && st.bannerDone {
		st.banner = composeBanner(st.bannerLines, w)
	}
	if (st.pending && time.Since(st.lastCompose) >= composeInterval) || widthChanged {
		st.pending = false
		st.lastCompose = time.Now()
		st.composedWidth = w
		// 在 compose 起点读取版本号，便于 applyFrame 识别并发点击期间落地的旧帧
		st.expandVer = t.expand.version()
		st.view, st.spans = t.composeView(st)
	}

	notice := t.fetchNotice(rs.Running, w)

	// 启动后轮询首次启动状态，离开 booting 即停止；config 态通过 bootField 触发一次性开页
	var bootField map[string]string
	if !st.bootDone {
		if fs, ok := t.fetchFirstStartup(); ok && fs.State != "booting" {
			st.bootDone = true
			if fs.State == "config" {
				bootField = fs.Fields
			}
		}
	}

	return frameMsg{
		view:      st.view,
		spans:     st.spans,
		expandVer: st.expandVer,
		todo:      st.todo,
		notice:    notice,
		running:   rs.Running,
		fatal:     rs.Fatal,
		bootField: bootField,
	}, true
}
