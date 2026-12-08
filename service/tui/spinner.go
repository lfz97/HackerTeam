package tui

import (
	"math"
	"strings"
	"time"

	sp "charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/lucasb-eyer/go-colorful"
)

var (
	// 8 点滑窗在 12 格轨道循环，与静态占位轨等宽
	defaultDynamicSpinner []string = []string{
		"••••••••    ",
		" ••••••••   ",
		"  ••••••••  ",
		"   •••••••• ",
		"    ••••••••",
		"•    •••••••",
		"••    ••••••",
		"•••    •••••",
		"••••    ••••",
		"•••••    •••",
		"••••••    ••",
		"•••••••    •",
	}
	defaultStaticSpinner = lipgloss.NewStyle().
				Foreground(lipgloss.Color(colorful.Hsv(hueCenter, satBase, staticVal).Hex())).
				Render(strings.Repeat("•", 12))
)

const colorSteps = 36

// 渐变色相锚定输入框边框紫（240° ± 20°）
const (
	hueCenter = 240.0
	hueSwing  = 20.0
	satBase   = 0.56
	valBase   = 0.84
	staticVal = 0.55
)

// borderHue 计算相位对应的边框色系色相值。
func borderHue(phase int) float64 {
	return hueCenter + hueSwing*math.Sin(2*math.Pi*float64(phase%360)/360)
}

// spinner 管理底部圆点滑窗动画与渐变色相。
type spinner struct {
	spinner   sp.Model
	isRunning bool
	phase     int
	static    string
}

// NewSpinner 创建包含动态帧与静态占位帧的 spinner。
func NewSpinner(frames []string, static string, fps time.Duration) *spinner {
	return &spinner{
		spinner: sp.New(
			sp.WithSpinner(sp.Spinner{
				Frames: frames,
				FPS:    fps,
			}),
			sp.WithStyle(lipgloss.NewStyle().Foreground(lipgloss.Color("205")))),
		static: static,
	}
}

// Start 启动 spinner 动画。
func (s *spinner) Start() tea.Cmd {
	s.isRunning = true
	return s.spinner.Tick
}

// Stop 停止 spinner 动画并回落静态帧。
func (s *spinner) Stop() {
	s.isRunning = false
}

func (s *spinner) Update(msg tea.Msg) tea.Cmd {
	switch m := msg.(type) {
	case sp.TickMsg:
		if s.isRunning {
			var cmd tea.Cmd
			s.spinner, cmd = s.spinner.Update(m)

			s.phase += 360 / colorSteps
			c := colorful.Hsv(borderHue(s.phase), satBase, valBase)
			s.spinner.Style = lipgloss.NewStyle().Foreground(lipgloss.Color(c.Hex()))

			return cmd
		}
	}

	return nil
}

func (s *spinner) View() string {
	if s.isRunning {
		return s.spinner.View()
	} else {
		return s.static
	}

}
