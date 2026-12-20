package app

import (
	"math"
	"testing"
	"time"
)

func TestVisionConfigOCROnly(t *testing.T) {
	v := visionConfig{RegionW: 100, RegionH: 20}.normalized()
	if !v.regionReady() {
		t.Fatalf("有坐标区就应该可用（OCR 不需要字形模板）")
	}
	if (visionConfig{RegionW: 0, RegionH: 0}).normalized().regionReady() {
		t.Fatalf("没有区域时不可用")
	}
	if got := (visionConfig{MoveMode: "HOLD"}).normalized().MoveMode; got != "hold" {
		t.Fatalf("moveMode 归一化 = %q", got)
	}
	if (visionConfig{MoveMode: "click"}).normalized().moveModeHold() {
		t.Fatalf("click 不应启用按住走位")
	}
}

func TestParseCoordTextOCR(t *testing.T) {
	cases := []struct {
		in   string
		x, y int32
		ok   bool
	}{
		{"326:322", 326, 322, true},
		{"326，322", 326, 322, true},
		{"３２６：３２２", 326, 322, true},
		{"3 2 6 : 3 2 2", 326, 322, true},
		{"326 322", 326, 322, true},
		{"S26:322", 526, 322, true},
		{"坐标：326,322", 326, 322, true},
		{"当前坐标 326.322", 326, 322, true},
		{"abc", 0, 0, false},
		{"", 0, 0, false},
	}
	for _, c := range cases {
		x, y, ok := parseCoordTextOCR(c.in)
		if ok != c.ok || (ok && (x != c.x || y != c.y)) {
			t.Fatalf("parseCoordTextOCR(%q)=%d,%d,%v want %d,%d,%v", c.in, x, y, ok, c.x, c.y, c.ok)
		}
	}
}

func TestOCRDirectionIndex(t *testing.T) {
	cases := []struct {
		dx, dy float64
		want   int
	}{
		{1, 0, 0}, {1, 1, 1}, {0, 1, 2}, {-1, 1, 3},
		{-1, 0, 4}, {-1, -1, 5}, {0, -1, 6}, {1, -1, 7},
	}
	for _, c := range cases {
		if got := ocrDirectionIndex(c.dx, c.dy); got != c.want {
			t.Fatalf("ocrDirectionIndex(%v,%v)=%d want %d", c.dx, c.dy, got, c.want)
		}
	}
}

func TestOCREscapeAimSkipsBlocked(t *testing.T) {
	var blocked [8]time.Time
	blocked[1] = time.Now().Add(time.Minute)
	ax, ay, idx := ocrEscapeAim(10, 0, &blocked, 0)
	if idx != 7 {
		t.Fatalf("+45° 被挡后应选 -45°（idx=7），实际 %d", idx)
	}
	if math.Hypot(ax, ay) < 9.99 || ay >= 0 {
		t.Fatalf("绕行方向应保持原距离并朝 -45°: (%v,%v)", ax, ay)
	}

	for i := range blocked {
		blocked[i] = time.Now().Add(time.Minute)
	}
	ax, ay, idx = ocrEscapeAim(10, 0, &blocked, 0)
	if idx != 1 || ay <= 0 {
		t.Fatalf("全部冷却时应清空记忆并取 +45°: idx=%d (%v,%v)", idx, ax, ay)
	}
	for i := range blocked {
		if !blocked[i].IsZero() {
			t.Fatal("全部冷却后应清空障碍方向记忆")
		}
	}
}
