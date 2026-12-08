package modeltext

import "testing"

// 非法 UTF-8 与控制字符经 JSON 转义为每字节 6 字节
func TestSize(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want int
	}{
		{"empty", "", 2},
		{"ascii", "hello\n", 9},
		{"chinese", "中文", 8},
		{"invalid", "\xB4\xB4", 14},
		{"nul", "\x00\x00", 14},
	}
	for _, tc := range cases {
		if got := Size(tc.in); got != tc.want {
			t.Errorf("%s: Size(%q) = %d, want %d", tc.name, tc.in, got, tc.want)
		}
	}
	for _, s := range []string{"a\nb", "\xB4", "\x00\x00\x00", "中文"} {
		if Size(s) < len(s)+2 {
			t.Errorf("Size(%q) = %d, smaller than raw %d", s, Size(s), len(s))
		}
	}
}

func TestTrimPartialRune(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"clean ascii", "abc", "abc"},
		{"clean chinese", "中", "中"},
		{"split rune", string([]byte{0xE4, 0xB8}), ""},
		{"split then clean", "a\xe4\xb8", "a"},
		{"invalid bytes kept", "\xB4\xB4", "\xB4\xB4"},
		{"invalid rune dropped", "\xE4\xB8\xB4\xB4", ""},
	}
	for _, tc := range cases {
		if got := string(TrimPartialRune([]byte(tc.in))); got != tc.want {
			t.Errorf("%s: TrimPartialRune(% x) = % x, want % x", tc.name, tc.in, got, tc.want)
		}
	}
}
