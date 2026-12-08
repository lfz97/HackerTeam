// Package modeltext 提供面向模型的文本序列化体积度量与 UTF-8 边界整形。
package modeltext

import (
	"encoding/json"
	"unicode/utf8"
)

// MaxInlineBytes 为单次内联返回给模型的 JSON 序列化体积上限。
const MaxInlineBytes = 64 << 10

// Size 返回字符串经 JSON 序列化后的字节数（含转义放大与两端引号）。
func Size(s string) int {
	b, _ := json.Marshal(s)
	return len(b)
}

// TrimPartialRune 去掉字节切片末尾被截断的不完整 UTF-8 字符。
func TrimPartialRune(b []byte) []byte {
	// UTF-8 单字符最长 4 字节，从末尾回退 4 字节必能找到 rune 起点
	for i := len(b) - 1; i >= 0 && i >= len(b)-4; i-- {
		if !utf8.RuneStart(b[i]) {
			continue
		}
		// 尾部序列无效说明该 rune 被截断，回退至其起点
		if !utf8.Valid(b[i:]) {
			return b[:i]
		}
		return b
	}
	return b
}
