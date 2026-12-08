package tui

import (
	"fmt"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// 启动横幅：无边框双栏极简布局（左梯度字标 + 标题，右系统信息），
// 按可用宽度裁剪信息行但不强行拉宽填充；窄终端自动降级为紧凑版。
// 拼版方法不读 model、宽度作参数传入，可以直接对 banner 单测。

const (
	// 渐变与品牌色：青 → 紫，与整体 UI 色系一致
	bannerGradientFrom = "#4FC3F7"
	bannerGradientTo   = "#A78BFA"

	bannerTitle     = "HackerTeam"
	bannerVersion   = "v3" //大版本号，发版时更新
	bannerLogoGap   = 3    // 左 logo 与右信息栏之间的间距
	bannerLogoW     = 19   // bannerLogo 固定显示列宽（"███████████████████" = 19 列）
	bannerRightMinW = 24   // 右栏压缩下限，低于它放弃双栏改走紧凑堆叠
)

// bannerLogo 机器人头像。刻意只用块元素（█▄▀）：制表符类是 East Asian
// Ambiguous 字符，CJK 环境的终端会渲染成 2 列而代码按 1 列计宽，必然
// 错位；块元素无条件 1 列，任何终端/字体都不会歪。
var bannerLogo = []string{
	"   ▄▄▄▄▄▄▄▄▄▄▄▄▄   ",
	"███████████████████",
	"█████   ███   █████",
	"▀█████████████████▀",
}

// banner 描述一条启动横幅：机器人字标 + Engine 的信息行。
type banner struct {
	logo []string // 字标行
	info []string // Engine 拼好的 "label<pad>value" 行
}

// newBanner 构造横幅。
func newBanner(infoLines []string) *banner {
	return &banner{
		logo: bannerLogo,
		info: infoLines,
	}
}

// compose 按可用宽度拼出横幅文本（不含首尾换行）。终端过窄放不下双栏时
// 自动降级为紧凑版。
func (b *banner) compose(width int) string {
	if twoCol := b.composeTwoCol(width); twoCol != "" {
		return twoCol
	}
	return b.composeCompact(width)
}

// composeTwoCol 无边框双栏布局：左栏标题 + 渐变 logo，右栏系统信息，
// 按内容自然收尾、不做满屏空白填充；宽度不足（返回空串）时由 compose 降级。
func (b *banner) composeTwoCol(width int) string {
	rightW := width - bannerLogoW - bannerLogoGap
	if rightW < bannerRightMinW {
		return "" // 放不下右栏，降级紧凑版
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

// composeCompact 窄终端降级版：logo 左、精简摘要行右，无边框。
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

// headlines 信息行（与 logo 行数对齐）：品牌名 / 模型 · 工具统计 / 工作目录。
func (b *banner) headlines() []string {
	m := make(map[string]string, len(b.info))
	for _, line := range b.info {
		if label, value := infoParts(line); label != "" {
			m[label] = value
		}
	}
	line2 := m["model"]
	if v := m["tools"]; v != "" {
		//value 以数字开头时补回标签词（tools），否则摘要丢失主语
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

// coloredLogo 逐行纵向渐变（青 → 紫）。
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

// brandText 品牌色文本。
func brandText(text string) string {
	return lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color(bannerGradientFrom)).
		Render(text)
}

// centerStyled 按纯文本显示宽度居中套色，超宽时退回截断对齐。
func centerStyled(plain string, w int, styleFn func(string) string) string {
	pw := ansi.StringWidth(plain)
	if pw >= w {
		return fitWidth(styleFn(plain), w)
	}
	padL := (w - pw) / 2
	padR := w - pw - padL
	return strings.Repeat(" ", padL) + styleFn(plain) + strings.Repeat(" ", padR)
}

// infoParts 拆 "label<pad到13列>value" 行：首个连续 2 空格之前是标签
// （如 model/endpoint），之后是值。
func infoParts(line string) (label, value string) {
	i := strings.Index(line, "  ")
	if i < 0 {
		return "", strings.TrimSpace(line)
	}
	return strings.TrimSpace(line[:i]), strings.TrimLeft(line[i:], " ")
}

// styleInfoLine 为 "label<pad>value" 保留列对齐并用两档灰区分键值层次；
// 非 "label  value" 格式的行整体走次文本色。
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

// ---------- 渐变辅助 ----------

// hexLerp 两个 hex 颜色按 t∈[0,1] 线性插值，返回 "#rrggbb"。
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

// ---------- 字符串拼版辅助（通用，不绑定 banner） ----------
//
// ANSI 输出下方括号就是字面量；宽度度量用 ansi.StringWidth（显示宽度、
// 宽字符与 ANSI 序列都正确处理）。

// subText 次文本色（信息行）。
func subText(text string) string {
	return lipgloss.NewStyle().Foreground(cSub).Render(text)
}

// fitWidth 截断 + 补齐到恰好 w 列。
func fitWidth(s string, w int) string {
	s = clampWidth(s, w)
	if pad := w - ansi.StringWidth(s); pad > 0 {
		s += strings.Repeat(" ", pad)
	}
	return s
}

// clampWidth 截断到不超过 w 列（超出时补省略号），w <= 0 返回空串。
func clampWidth(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if ansi.StringWidth(s) > w {
		s = ansi.Truncate(s, w-1, "…")
	}
	// ansi.Truncate 保证宽度不超 w，这里只做防御性兜底
	for ansi.StringWidth(s) > w {
		runes := []rune(s)
		if len(runes) == 0 {
			break
		}
		s = string(runes[:len(runes)-1])
	}
	return s
}

// composeBanner 组装启动横幅文本（StartupInfo 就绪后首轮组装，resize 时按新宽重排）。
func composeBanner(infoLines []string, width int) string {
	b := newBanner(infoLines)
	return "\n" + b.compose(width) + "\n\n"
}
