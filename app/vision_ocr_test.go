package app

import "testing"

func TestVisionCoordSourceDefaultsToOCR(t *testing.T) {
	v := visionConfig{RegionW: 100, RegionH: 20}.normalized()
	if !v.useOCR() || v.CoordSource != coordSourceOCR {
		t.Fatalf("默认坐标来源应为 OCR: %+v", v)
	}
	if !v.coordsReady() {
		t.Fatalf("OCR 模式有区域就应该可用，不要求字形模板")
	}

	v = visionConfig{RegionW: 100, RegionH: 20, CoordSource: coordSourceTemplate}.normalized()
	if v.useOCR() {
		t.Fatalf("template 配置不应走 OCR")
	}
	if v.coordsReady() {
		t.Fatalf("模板模式没有字形时不应可用")
	}
	v.Glyphs = map[string]glyphTpl{"0": {W: 5, H: 7, Bits: make([]byte, 35)}}
	if !v.coordsReady() {
		t.Fatalf("模板模式有字形后应可用")
	}

	if (visionConfig{RegionW: 0, RegionH: 0}).normalized().coordsReady() {
		t.Fatalf("没有区域时不可用")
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
