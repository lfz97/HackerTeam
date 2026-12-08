package tui

import (
	"fmt"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	bannerGradientFrom = "#4FC3F7"
	bannerGradientTo   = "#A78BFA"

	bannerTitle     = "HackerTeam"
	bannerVersion   = "v3"
	bannerLogoGap   = 3
	bannerLogoW     = 19
	bannerRightMinW = 24
)

// bannerLogo 仅使用块元素（█▄▀），避免制表符在 CJK 环境下因 East Asian Ambiguous 宽度按 2 列渲染而错位。
var bannerLogo = []string{
	"   ▄▄▄▄▄▄▄▄▄▄▄▄▄   ",
	"███████████████████",
	"█████   ███   █████",
	"▀█████████████████▀",
}

// banner 描述启动横幅的字标与系统信息行。
type banner struct {
	logo []string
	info []string
}

func newBanner(infoLines []string) *banner {
	return &banner{
		logo: bannerLogo,
		info: infoLines,
	}
}

// compose 按可用宽度拼接横幅文本，宽度不足时降级为紧凑版。
func (b *banner) compose(width int) string {
	if twoCol := b.composeTwoCol(width); twoCol != "" {
		return twoCol
	}
	return b.composeCompact(width)
}

// composeTwoCol 拼接无边框双栏横幅，右栏宽度不足时返回空串触发降级。
func (b *banner) composeTwoCol(width int) string {
	rightW := width - bannerLogoW - bannerLogoGap
	if rightW < bannerRightMinW {
		return ""
	}

	left := make([]string, 0, 1+len(b.logo))
	left = append(left, centerStyled(bannerTitle+" "+bannerVersion, bannerLogoW, brandText))
	left = append(left, b.coloredLogo()...)

	stats := make([]string, 0, len(b.info))
	for _, line := range b.info {
		if strings.TrimSpace(line) != "" {
			stats = append(stats, styleInfoLine(line))
		}
	}

	rows := max(len(left), len(stats))
	var s strings.Builder
	gap := strings.Repeat(" ", bannerLogoGap)
	for i := 0; i < rows; i++ {
		if i > 0 {
			s.WriteByte('\n')
		}
		var lcell string
		if i < len(left) {
			lcell = left[i]
		}
		if i < len(stats) {
			s.WriteString(fitWidth(lcell, bannerLogoW) + gap + clampWidth(stats[i], rightW))
		} else {
			s.WriteString(strings.TrimRight(lcell, " "))
		}
	}
	return s.String()
}

// composeCompact 拼接窄终端降级版横幅。
func (b *banner) composeCompact(width int) string {
	clamp := func(s string) string {
		if width <= 0 {
			return s
		}
		return clampWidth(s, width)
	}

	headlines := b.headlines()
	logo := b.coloredLogo()

	var s strings.Builder
	for i, row := range logo {
		line := row
		if i < len(headlines) && headlines[i] != "" {
			line += strings.Repeat(" ", bannerLogoGap) + headlines[i]
		}
		s.WriteString(clamp(line))
		if i < len(logo)-1 {
			s.WriteString("\n")
		}
	}
	return s.String()
}

// headlines 提取紧凑版使用的品牌、模型与目录摘要行。
func (b *banner) headlines() []string {
	m := make(map[string]string, len(b.info))
	for _, line := range b.info {
		if label, value := infoParts(line); label != "" {
			m[label] = value
		}
	}
	line2 := m["model"]
	if v := m["tools"]; v != "" {
		// 纯数字统计补回 tools 前缀，避免摘要缺少主语
		if v[0] >= '0' && v[0] <= '9' {
			v = "tools " + v
		}
		if line2 != "" {
			line2 += " · "
		}
		line2 += v
	}
	return []string{
		brandText(bannerTitle + " " + bannerVersion),
		subText(line2),
		subText(m["cwd"]),
	}
}

// coloredLogo 生成纵向渐变字标行。
func (b *banner) coloredLogo() []string {
	out := make([]string, len(b.logo))
	for i, row := range b.logo {
		t := 0.0
		if len(b.logo) > 1 {
			t = float64(i) / float64(len(b.logo)-1)
		}
		out[i] = colorText(lipgloss.Color(hexLerp(bannerGradientFrom, bannerGradientTo, t)), row)
	}
	return out
}

func brandText(text string) string {
	return lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color(bannerGradientFrom)).
		Render(text)
}

// centerStyled 按显示宽度居中内容并套用样式。
func centerStyled(plain string, w int, styleFn func(string) string) string {
	pw := ansi.StringWidth(plain)
	if pw >= w {
		return fitWidth(styleFn(plain), w)
	}
	padL := (w - pw) / 2
	padR := w - pw - padL
	return strings.Repeat(" ", padL) + styleFn(plain) + strings.Repeat(" ", padR)
}

// infoParts 按首个连续双空格拆分键值对信息行。
func infoParts(line string) (label, value string) {
	i := strings.Index(line, "  ")
	if i < 0 {
		return "", strings.TrimSpace(line)
	}
	return strings.TrimSpace(line[:i]), strings.TrimLeft(line[i:], " ")
}

// styleInfoLine 为键值对信息行按标签与值分层着色。
func styleInfoLine(line string) string {
	i := strings.Index(line, "  ")
	if i < 0 {
		return subText(line)
	}
	valStart := i
	for valStart < len(line) && line[valStart] == ' ' {
		valStart++
	}
	labelPad := line[:valStart]
	value := line[valStart:]
	if value == "" {
		return colorText(cFgMuted, line)
	}
	return colorText(cFgMuted, labelPad) + colorText(cFgSubtle, value)
}

// hexLerp 对两个十六进制颜色按 t∈[0,1] 线性插值。
func hexLerp(from, to string, t float64) string {
	parse := func(c string) (r, g, b float64) {
		c = strings.TrimPrefix(c, "#")
		if len(c) != 6 {
			return 0, 0, 0
		}
		rr, _ := strconv.ParseUint(c[0:2], 16, 8)
		gg, _ := strconv.ParseUint(c[2:4], 16, 8)
		bb, _ := strconv.ParseUint(c[4:6], 16, 8)
		return float64(rr), float64(gg), float64(bb)
	}
	r1, g1, b1 := parse(from)
	r2, g2, b2 := parse(to)
	r := uint8(r1 + (r2-r1)*t)
	g := uint8(g1 + (g2-g1)*t)
	b := uint8(b1 + (b2-b1)*t)
	return fmt.Sprintf("#%02x%02x%02x", r, g, b)
}

func subText(text string) string {
	return lipgloss.NewStyle().Foreground(cFgMuted).Render(text)
}

// fitWidth 将字符串截断或右侧补空格至恰好 w 列。
func fitWidth(s string, w int) string {
	s = clampWidth(s, w)
	if pad := w - ansi.StringWidth(s); pad > 0 {
		s += strings.Repeat(" ", pad)
	}
	return s
}

// clampWidth 将字符串截断至不超过 w 个显示列。
func clampWidth(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if ansi.StringWidth(s) > w {
		s = ansi.Truncate(s, w-1, "…")
	}
	// 兜底裁剪以防极窄或异常宽字符组合仍超宽
	for ansi.StringWidth(s) > w {
		runes := []rune(s)
		if len(runes) == 0 {
			break
		}
		s = string(runes[:len(runes)-1])
	}
	return s
}

// composeBanner 组装带首尾换行的启动横幅文本。
func composeBanner(infoLines []string, width int) string {
	b := newBanner(infoLines)
	return "\n" + b.compose(width) + "\n\n"
}
