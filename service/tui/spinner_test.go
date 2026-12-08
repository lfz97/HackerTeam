package tui

import (
	"testing"
	"time"

	"charm.land/lipgloss/v2"
)

func TestSpinnerFrameWidthStable(t *testing.T) {
	want := lipgloss.Width(defaultStaticSpinner)
	for i, f := range defaultDynamicSpinner {
		if w := lipgloss.Width(f); w != want {
			t.Fatalf("frame[%d] width=%d, want %d", i, w, want)
		}
	}
}

func TestSpinnerHueAnchoredToBorder(t *testing.T) {
	for p := 0; p < 360; p++ {
		h := borderHue(p)
		if h < hueCenter-hueSwing || h > hueCenter+hueSwing {
			t.Fatalf("phase=%d hue=%v 超出边框紫 ±%v 摆幅", p, h, hueSwing)
		}
	}
}

func TestSpinnerViewState(t *testing.T) {
	s := NewSpinner(defaultDynamicSpinner, defaultStaticSpinner, time.Millisecond)
	if s.View() != defaultStaticSpinner {
		t.Fatal("空闲态应显示静态帧")
	}
	s.isRunning = true
	if s.View() == defaultStaticSpinner {
		t.Fatal("运行态应显示动画帧")
	}
}
