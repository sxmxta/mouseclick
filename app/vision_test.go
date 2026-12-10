package app

import (
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// drawTestDigits 在灰度图上画几块方块当"数字"，用于验证切分和匹配链路
func drawTestDigits(w, h int32, blocks [][4]int32) *image.Gray {
	img := image.NewGray(image.Rect(0, 0, int(w), int(h)))
	for i := range img.Pix {
		img.Pix[i] = 16
	}
	for _, b := range blocks {
		for y := b[1]; y < b[3]; y++ {
			for x := b[0]; x < b[2]; x++ {
				img.Pix[int(y)*img.Stride+int(x)] = 220
			}
		}
	}
	return img
}

func TestSplitRecognizeParse(t *testing.T) {
	// 四段形状各异的图形 + 一个"冒号"小段，中间留空列
	img := drawTestDigits(40, 12, [][4]int32{
		{2, 2, 4, 11},   // 数字1：竖条
		{7, 2, 11, 5},   // 数字2：上横
		{7, 6, 9, 10},   // 数字2：左下块（与上横同列范围）
		{14, 2, 15, 4},  // 冒号上点
		{14, 6, 15, 9},  // 冒号下点（与上点同列）
		{17, 2, 19, 11}, // 数字3：右竖
		{19, 5, 22, 8},  // 数字3：中横
	})
	fg, w, h := binarizeRegion(img)
	segs := splitGlyphs(fg, w, h)
	if len(segs) != 4 {
		t.Fatalf("segments = %d, want 4", len(segs))
	}
	tpls := map[string]glyphTpl{}
	chars := []string{"1", "2", ":", "3"}
	for i, seg := range segs {
		tpls[chars[i]] = glyphTpl{W: seg.W, H: seg.H, Bits: seg.Bits}
	}
	text, unknown, _ := recognizeText(segs, tpls)
	if unknown != 0 || text != "12:3" {
		t.Fatalf("recognize = %q unknown=%d, want 12:3", text, unknown)
	}
	x, y, ok := parseCoordText(text)
	if !ok || x != 12 || y != 3 {
		t.Fatalf("parse 12:3 = (%d,%d,%v), want (12,3,true)", x, y, ok)
	}

	x, y, ok = parseCoordText("12:345")
	if !ok || x != 12 || y != 345 {
		t.Fatalf("parse 12:345 = (%d,%d,%v)", x, y, ok)
	}
}

func TestGlyphScoreShift(t *testing.T) {
	a := glyphTpl{W: 3, H: 3, Bits: []byte{0, 0, 0, 0, 1, 0, 0, 0, 0}}
	b := glyphSeg{W: 3, H: 3, Bits: []byte{0, 0, 0, 0, 0, 1, 0, 0, 0}}
	if s := scoreGlyph(b, a); s < 0.4 {
		t.Fatalf("一格错位的相似度 = %v，太低", s)
	}
	c := glyphSeg{W: 3, H: 3, Bits: []byte{1, 0, 1, 0, 0, 1, 1, 0, 1}}
	if s := scoreGlyph(c, a); s > 0.3 {
		t.Fatalf("无关图形相似度 = %v，太高", s)
	}
}

func TestWorldToScreenInverse(t *testing.T) {
	v := visionConfig{
		Matrix: [4]float64{0.02, -0.01, 0.01, -0.02}, // 模拟斜向坐标轴
	}
	dx, dy := 10.0, -4.0
	px, py, ok := v.worldToScreen(dx, dy)
	if !ok {
		t.Fatal("worldToScreen failed")
	}
	// 再用正向矩阵乘回去验证
	gotX := v.Matrix[0]*px + v.Matrix[1]*py
	gotY := v.Matrix[2]*px + v.Matrix[3]*py
	if math.Abs(gotX-dx) > 1e-9 || math.Abs(gotY-dy) > 1e-9 {
		t.Fatalf("来回换算误差 (%v,%v)", gotX-dx, gotY-dy)
	}
}

func TestVisionConfigNormalized(t *testing.T) {
	v := visionConfig{
		RegionX: -5,
		RegionW: 9999,
		RegionH: 50,
		Glyphs: map[string]glyphTpl{
			"1": {W: 3, H: 3, Bits: make([]byte, 9)},
			"":  {W: 3, H: 3, Bits: make([]byte, 9)}, // 非法键
			"2": {W: 3, H: 3, Bits: make([]byte, 8)}, // 位图大小不对
		},
		Calibrated: true,
		Matrix:     [4]float64{1e9, 0, 0, 1e9}, // 不平滑的矩阵
	}
	out := v.normalized()
	if out.RegionX != 0 || out.RegionW != regionMaxDim {
		t.Fatalf("region = %d,%d", out.RegionX, out.RegionW)
	}
	if len(out.Glyphs) != 1 {
		t.Fatalf("glyphs = %d, want 1", len(out.Glyphs))
	}
	if out.Calibrated {
		t.Fatal("非法矩阵应让校准失效")
	}
}

func TestVerifyShotChanged(t *testing.T) {
	a := &verifyShot{w: 10, h: 10, pix: make([]byte, 100)}
	b := &verifyShot{w: 10, h: 10, pix: make([]byte, 100)}
	copy(b.pix, a.pix)
	b.pix[0] = 200 // 1/100=1%，低于 2% 阈值且不足绝对像素下限
	if verifyShotChanged(a, b) {
		t.Fatal("单像素变化不应判为生效")
	}
	b.pix[1], b.pix[2], b.pix[3] = 200, 200, 200 // 4/100=4%
	if !verifyShotChanged(a, b) {
		t.Fatal("4% 变化应判为生效")
	}
	small := &verifyShot{w: 5, h: 10, pix: make([]byte, 50)}
	if verifyShotChanged(a, small) {
		t.Fatal("尺寸不一致不应判为生效")
	}
	if verifyShotChanged(nil, b) {
		t.Fatal("nil 快照不应判为生效")
	}
}

func TestVerifyTinyChange(t *testing.T) {
	// 画图里一个笔点只有 2×2 像素：50×50 校验区占比 0.16%，
	// 属于“小而真实”的变化，必须判通过
	a := &verifyShot{w: 50, h: 50, pix: make([]byte, 2500)}
	b := &verifyShot{w: 50, h: 50, pix: make([]byte, 2500)}
	copy(b.pix, a.pix)
	b.pix[10], b.pix[11], b.pix[60], b.pix[61] = 220, 220, 220, 220
	if !verifyShotChanged(a, b) {
		t.Fatal("小区域 4 像素笔点应判为生效（tiny 规则）")
	}
	// 大区域里同样的 4 像素只占 0.013%，属于噪点量级，不应误判
	big := &verifyShot{w: 300, h: 100, pix: make([]byte, 30000)}
	big2 := &verifyShot{w: 300, h: 100, pix: make([]byte, 30000)}
	copy(big2.pix, big.pix)
	big2.pix[0], big2.pix[1], big2.pix[2], big2.pix[3] = 220, 220, 220, 220
	if verifyShotChanged(big, big2) {
		t.Fatal("大区域零星 4 像素不应判为生效")
	}
}

func TestStepVerifyNormalize(t *testing.T) {
	noArea := seqStep{Action: actClick, Verify: true, VerifyW: 2, VerifyH: 20}
	if noArea.normalized().Verify {
		t.Fatal("校验区过小应关掉校验")
	}
	okStep := seqStep{Action: actClick, Verify: true, VerifyX: 10, VerifyY: 20, VerifyW: 60, VerifyH: 14, VerifyRetry: 9}
	n := okStep.normalized()
	if !n.Verify || n.VerifyRetry != 3 {
		t.Fatalf("verify=%v retry=%d", n.Verify, n.VerifyRetry)
	}
	moveStep := seqStep{Action: actMove, X: 1, Y: 2, Verify: true, VerifyW: 60, VerifyH: 14}
	if moveStep.normalized().Verify {
		t.Fatal("走到坐标应忽略画面校验")
	}
}

func TestDragPathNormalize(t *testing.T) {
	pts := make([]seqPoint, 0, maxDragPathPoints+40)
	for i := 0; i < maxDragPathPoints+40; i++ {
		pts = append(pts, seqPoint{X: int32(i), Y: int32(i)})
	}
	s := seqStep{Action: actDrag, X: 0, Y: 0, X2: 999, Y2: 999, Param: 12, Path: pts}
	n := s.normalized()
	if len(n.Path) < 2 || len(n.Path) > maxDragPathPoints {
		t.Fatalf("path len = %d, want 2..%d", len(n.Path), maxDragPathPoints)
	}
	if n.X != n.Path[0].X || n.Y != n.Path[0].Y ||
		n.X2 != n.Path[len(n.Path)-1].X || n.Y2 != n.Path[len(n.Path)-1].Y {
		t.Fatalf("endpoints not synced: (%d,%d)->(%d,%d)", n.X, n.Y, n.X2, n.Y2)
	}
	if last := n.Path[len(n.Path)-1]; last.X != int32(maxDragPathPoints+39) {
		t.Fatalf("loose last point = %+v", last)
	}

	one := seqStep{Action: actDrag, X: 5, Y: 5, X2: 6, Y2: 6, Path: []seqPoint{{X: 5, Y: 5}}}
	if one.normalized().Path != nil {
		t.Fatal("单点轨迹应清空并退回直线")
	}
	click := seqStep{Action: actClick, Path: []seqPoint{{X: 1, Y: 1}, {X: 2, Y: 2}}}
	if click.normalized().Path != nil {
		t.Fatal("非拖拽动作不应保留轨迹")
	}
}

// composeGlyphStrip 把模板原图按文件名顺序拼成一条“模拟坐标区”灰度图
func composeGlyphStrip(t *testing.T, dir string, names []string) *image.Gray {
	t.Helper()
	var crops []image.Image
	bg := color.RGBA{A: 255}
	stripW := 3
	for _, name := range names {
		f, err := os.Open(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatalf("open %s: %v", name, err)
		}
		m, _, err := image.Decode(f)
		f.Close()
		if err != nil {
			t.Fatalf("decode %s: %v", name, err)
		}
		if len(crops) == 0 {
			r, g, b, a := m.At(m.Bounds().Min.X, m.Bounds().Min.Y).RGBA()
			bg = color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), uint8(a >> 8)}
		}
		crops = append(crops, m)
		stripW += m.Bounds().Dx() + 3
	}
	maxH := 0
	for _, m := range crops {
		if m.Bounds().Dy() > maxH {
			maxH = m.Bounds().Dy()
		}
	}
	strip := image.NewRGBA(image.Rect(0, 0, stripW, maxH+2))
	draw.Draw(strip, strip.Bounds(), &image.Uniform{C: bg}, image.Point{}, draw.Src)
	x := 3
	for _, m := range crops {
		r := image.Rect(x, 1, x+m.Bounds().Dx(), 1+m.Bounds().Dy())
		draw.Draw(strip, r, m, m.Bounds().Min, draw.Src)
		x += m.Bounds().Dx() + 3
	}
	gray := image.NewGray(strip.Bounds())
	draw.Draw(gray, gray.Bounds(), strip, image.Point{}, draw.Src)
	return gray
}

// TestImportGlyphTemplatesRealAssets 用 resources/number 的真实素材验证“导入模板”：
// 模板预处理必须和屏幕切字同源——把原图拼成模拟坐标区，走屏幕同款链路
// 必须原样认出数字和冒号
func TestImportGlyphTemplatesRealAssets(t *testing.T) {
	dir := filepath.Join("..", "resources", "number")
	if _, err := os.Stat(dir); err != nil {
		t.Skipf("素材目录不存在: %v", err)
	}
	tpls, err := loadGlyphTemplates(dir)
	if err != nil {
		t.Fatalf("loadGlyphTemplates: %v", err)
	}
	for d := '0'; d <= '9'; d++ {
		tpl, ok := tpls[string(d)]
		if !ok || tpl.W < 1 || tpl.H < 2 || int32(len(tpl.Bits)) != tpl.W*tpl.H {
			t.Fatalf("模板 %c 无效: %+v", d, tpl)
		}
	}
	if _, ok := tpls[":"]; !ok {
		t.Fatalf("缺冒号模板（mh.png），已载入 %d 个", len(tpls))
	}

	gray := composeGlyphStrip(t, dir, []string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"})
	fg, w, h := binarizeRegion(gray)
	segs := splitGlyphs(fg, w, h)
	text, unknown, worst := recognizeText(segs, tpls)
	if unknown != 0 || text != "0123456789" {
		t.Fatalf("digit strip: recognize = %q unknown=%d", text, unknown)
	}
	if worst < 0.9 {
		t.Fatalf("worst score = %.3f, want >= 0.9", worst)
	}

	// 带冒号的坐标串必须整段认出，并能解析出 X/Y
	gray = composeGlyphStrip(t, dir, []string{"0", "1", "2", "mh", "3", "4", "5"})
	fg, w, h = binarizeRegion(gray)
	segs = splitGlyphs(fg, w, h)
	text, unknown, _ = recognizeText(segs, tpls)
	if unknown != 0 || text != "012:345" {
		t.Fatalf("coord strip: recognize = %q unknown=%d, want 012:345", text, unknown)
	}
	x, y, ok := parseCoordText(text)
	if !ok || x != 12 || y != 345 {
		t.Fatalf("parse = (%d,%d,%v), want (12,345,true)", x, y, ok)
	}
}

// TestLoadGlyphTemplatesMissing 缺数字文件时给出明确错误
func TestLoadGlyphTemplatesMissing(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join("..", "resources", "number", "0.png")
	data, err := os.ReadFile(src)
	if err != nil {
		t.Skipf("素材不存在: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "0.png"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = loadGlyphTemplates(dir)
	if err == nil || !strings.Contains(err.Error(), "缺少数字图片") {
		t.Fatalf("err = %v, want 缺少数字图片", err)
	}
}

// TestRecognizeTestdataCoords 用 testdata 里的游戏实拍坐标截图验证整条识别链：
// 二值化 → 切字形 → 模板匹配 → 解析 X/Y，期望值与文件名（如 19-41）一致
func TestRecognizeTestdataCoords(t *testing.T) {
	dir := filepath.Join("..", "resources", "number")
	tpls, err := loadGlyphTemplates(dir)
	if err != nil {
		t.Skipf("模板素材不可用: %v", err)
	}
	td := filepath.Join(dir, "testdata")
	entries, err := os.ReadDir(td)
	if err != nil {
		t.Skipf("testdata 不存在: %v", err)
	}
	checked := 0
	for _, e := range entries {
		if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".png") {
			continue
		}
		stem := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		parts := strings.Split(stem, "-")
		if len(parts) != 2 {
			continue // 文件名不是 X-Y 约定就不当坐标用例
		}
		f, err := os.Open(filepath.Join(td, e.Name()))
		if err != nil {
			t.Fatalf("open %s: %v", e.Name(), err)
		}
		src, _, err := image.Decode(f)
		f.Close()
		if err != nil {
			t.Fatalf("decode %s: %v", e.Name(), err)
		}
		gray := image.NewGray(src.Bounds())
		draw.Draw(gray, gray.Bounds(), src, src.Bounds().Min, draw.Src)
		x, y, text, rerr := recognizeRegionImage(gray, visionConfig{Glyphs: tpls})
		t.Logf("%s: text=%q parse=(%d,%d) err=%v", e.Name(), text, x, y, rerr)
		wantX, _ := strconv.Atoi(parts[0])
		wantY, _ := strconv.Atoi(parts[1])
		if rerr != nil || int(x) != wantX || int(y) != wantY {
			dumpSegDiag(t, "亮核", gray, tpls)
			dumpSegDiag(t, "Otsu", gray, tpls)
			t.Errorf("%s: parse=(%d,%d) err=%v, want (%d,%d)", e.Name(), x, y, rerr, wantX, wantY)
		}
		checked++
	}
	if checked == 0 {
		t.Skip("testdata 里没有 X-Y 命名的用例")
	}
}

// TestMoveButtonConfig 走位按键配置：right 生效，非法值回退左键
func TestMoveButtonConfig(t *testing.T) {
	if n := (visionConfig{MoveButton: "right"}).normalized(); n.MoveButton != "right" || n.moveButton() != btnRight {
		t.Fatalf("right: %q %v", n.MoveButton, n.moveButton())
	}
	if n := (visionConfig{MoveButton: "Middle"}).normalized(); n.MoveButton != "" || n.moveButton() != btnLeft {
		t.Fatalf("非法值应回左键: %q", n.MoveButton)
	}
	if (visionConfig{}).normalized().moveButton() != btnLeft {
		t.Fatal("默认应为左键")
	}
}

// TestMoveToleranceZeroDefault 走到坐标误差默认 0（精确到目标格），显式值保留
func TestMoveToleranceZeroDefault(t *testing.T) {
	if n := (seqStep{Action: actMove, X: 1, Y: 2, Param: -3}).normalized(); n.Param != 0 {
		t.Fatalf("负值应归 0: %d", n.Param)
	}
	if k := (seqStep{Action: actMove, X: 1, Y: 2, Param: 3}).normalized(); k.Param != 3 {
		t.Fatalf("显式误差应保留: %d", k.Param)
	}
	if z := (seqStep{Action: actMove, X: 1, Y: 2}).normalized(); z.Param != 0 {
		t.Fatalf("未填应保持 0: %d", z.Param)
	}
}

// TestNormalizedKeepsNarrowGlyph 1 像素宽的冒号模板不能在配置加载时被清掉
func TestNormalizedKeepsNarrowGlyph(t *testing.T) {
	v := visionConfig{Glyphs: map[string]glyphTpl{
		":": {W: 1, H: 6, Bits: make([]byte, 6)},
		"0": {W: 5, H: 8, Bits: make([]byte, 40)},
		"坏": {W: 0, H: 0, Bits: nil},
	}}
	n := v.normalized()
	if _, ok := n.Glyphs[":"]; !ok {
		t.Fatal("单像素宽的冒号模板不应被清掉")
	}
	if _, ok := n.Glyphs["0"]; !ok {
		t.Fatal("正常模板不应被清掉")
	}
	if _, ok := n.Glyphs["坏"]; ok {
		t.Fatal("无效模板应被清掉")
	}
}

// dumpSegDiag 识别失败时的切字诊断：打印二值化位图与每段最佳匹配分
func dumpSegDiag(t *testing.T, mode string, gray *image.Gray, tpls map[string]glyphTpl) {
	t.Helper()
	var fg []byte
	var w, h int32
	if mode == "亮核" {
		fg, w, h = binarizeRegion(gray)
	} else {
		fg, w, h = binarizeRegionOtsu(gray)
	}
	segs := splitGlyphs(fg, w, h)
	t.Logf("[%s] segs=%d", mode, len(segs))
	for y := int32(0); y < h; y++ {
		row := ""
		for x := int32(0); x < w; x++ {
			if fg[y*w+x] != 0 {
				row += "#"
			} else {
				row += "."
			}
		}
		t.Logf("  %2d %s", y, row)
	}
	for i, seg := range segs {
		bestCh, bestScore := byte('?'), 0.0
		for ch, tpl := range tpls {
			if s := scoreGlyph(seg, tpl); s > bestScore {
				bestCh, bestScore = ch[0], s
			}
		}
		t.Logf("  [%s] seg#%d %dx%d best=%c score=%.2f", mode, i, seg.W, seg.H, bestCh, bestScore)
	}
}

// TestSeqConfigLoopGap 循环间隔归一化：负值归 0，上限 3600，正常值保留
func TestSeqConfigLoopGap(t *testing.T) {
	if c := (seqConfig{LoopGapSec: -5}).normalized(); c.LoopGapSec != 0 {
		t.Fatalf("负值应归 0: %d", c.LoopGapSec)
	}
	if c := (seqConfig{LoopGapSec: 999999}).normalized(); c.LoopGapSec != 3600 {
		t.Fatalf("上限应 3600: %d", c.LoopGapSec)
	}
	if c := (seqConfig{LoopGapSec: 42}).normalized(); c.LoopGapSec != 42 {
		t.Fatalf("正常值应保留: %d", c.LoopGapSec)
	}
}

func TestSegmentsNeedLearningAndSignature(t *testing.T) {
	img := drawTestDigits(40, 12, [][4]int32{
		{2, 2, 4, 11},
		{7, 2, 11, 5},
		{7, 6, 9, 10},
		{14, 2, 15, 4},
		{14, 6, 15, 9},
		{17, 2, 19, 11},
		{19, 5, 22, 8},
	})
	fg, w, h := binarizeRegion(img)
	segs := splitGlyphs(fg, w, h)
	tpls := map[string]glyphTpl{}
	chars := []string{"1", "2", ":", "3"}
	for i, seg := range segs {
		tpls[chars[i]] = glyphTpl{W: seg.W, H: seg.H, Bits: seg.Bits}
	}
	if segmentsNeedLearning(segs, tpls) {
		t.Fatal("全部字形都已学过，不应再要求学习")
	}
	if !segmentsNeedLearning(segs, map[string]glyphTpl{}) {
		t.Fatal("没有模板时应要求学习")
	}
	partial := map[string]glyphTpl{"1": tpls["1"]}
	if !segmentsNeedLearning(segs, partial) {
		t.Fatal("缺模板时应要求学习")
	}

	sig1 := segmentsSignature(segs)
	if sig1 != segmentsSignature(segs) {
		t.Fatal("相同字形签名应一致")
	}
	segs2 := make([]glyphSeg, len(segs))
	copy(segs2, segs)
	segs2[0].Bits = append([]byte{}, segs[0].Bits...)
	segs2[0].Bits[0] ^= 1
	if sig1 == segmentsSignature(segs2) {
		t.Fatal("位图变化后签名应不同")
	}
}

func TestScriptConfigFileRoundTrip(t *testing.T) {
	hide := false
	exp := scriptConfigFile{
		App:              "mouseclick",
		Kind:             scriptConfigKind,
		Version:          1,
		InputMode:        inputModeMessage,
		Hotkey:           "Ctrl+F8",
		RecordHotkey:     "F10",
		RecordHideWindow: &hide,
		Sequence: seqConfig{
			Steps: []seqStep{{
				Action: actMove, X: 10, Y: 20, Param: 2, DelayMs: 50, Repeat: 1, MoveTimeoutSec: 60,
			}},
			LoopMode: loopOnce,
		},
		Vision: visionConfig{
			Process: "game.exe", RegionX: 1, RegionY: 2, RegionW: 50, RegionH: 12,
			Glyphs: map[string]glyphTpl{"1": {W: 2, H: 2, Bits: make([]byte, 4)}},
		},
	}
	data, err := json.Marshal(exp)
	if err != nil {
		t.Fatal(err)
	}
	var got scriptConfigFile
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Kind != scriptConfigKind || got.InputMode != inputModeMessage {
		t.Fatalf("roundtrip kind=%q input=%q", got.Kind, got.InputMode)
	}
	if got.Hotkey != "Ctrl+F8" || got.RecordHotkey != "F10" {
		t.Fatalf("roundtrip hotkeys = %q/%q", got.Hotkey, got.RecordHotkey)
	}
	if got.RecordHideWindow == nil || *got.RecordHideWindow {
		t.Fatalf("roundtrip recordHideWindow = %v", got.RecordHideWindow)
	}
	seq := got.Sequence.normalized()
	if len(seq.Steps) != 1 || seq.Steps[0].MoveTimeoutSec != 60 || seq.Steps[0].Action != actMove {
		t.Fatalf("sequence roundtrip = %+v", seq.Steps)
	}
	vis := got.Vision.normalized()
	if vis.Process != "game.exe" || !vis.regionReady() || len(vis.Glyphs) != 1 {
		t.Fatalf("vision roundtrip = %+v", vis)
	}
	// 旧文件没有 recordHideWindow 字段时保持 nil，由导入逻辑回退默认“隐藏”
	var oldFile scriptConfigFile
	if err := json.Unmarshal([]byte(`{"kind":"script-config","version":1}`), &oldFile); err != nil {
		t.Fatal(err)
	}
	if oldFile.RecordHideWindow != nil {
		t.Fatal("旧格式不应有 recordHideWindow")
	}
}

func TestRunLogSnapshotAndClear(t *testing.T) {
	old := scriptLog
	defer func() { scriptLog = old }()
	scriptLog = &scriptRunLog{path: filepath.Join(t.TempDir(), "script.log")}

	slogf("first %d", 1)
	slogf("second")
	snap := runLogSnapshot()
	if len(snap) != 2 || !strings.Contains(snap[0], "first 1") {
		t.Fatalf("snapshot = %v", snap)
	}
	if lines, total := runLogSnapshotWithTotal(); len(lines) != 2 || total != 2 {
		t.Fatalf("total = %d lines=%d, want 2/2", total, len(lines))
	}
	// 时间戳只保留时分秒：HH:MM:SS 前缀
	if len(snap[0]) < 8 || snap[0][2] != ':' || snap[0][5] != ':' {
		t.Fatalf("日志时间格式不对: %q", snap[0])
	}
	if _, err := os.Stat(runLogFilePath()); err != nil {
		t.Fatalf("日志文件未落盘: %v", err)
	}
	clearScriptLog()
	if len(runLogSnapshot()) != 0 {
		t.Fatal("清空后内存仍有日志")
	}
	if _, total := runLogSnapshotWithTotal(); total != 0 {
		t.Fatalf("清空后 total = %d, want 0", total)
	}
	if _, err := os.Stat(runLogFilePath()); !os.IsNotExist(err) {
		t.Fatal("清空后日志文件应删除")
	}
}

func TestRunLogRingKeepsTotal(t *testing.T) {
	old := scriptLog
	defer func() { scriptLog = old }()
	scriptLog = &scriptRunLog{path: filepath.Join(t.TempDir(), "ring.log")}
	// 超过环形上限后仍能通过 total 增量追读（日志面板冻结 bug 的回归）
	extra := runLogMaxLines + 10
	for i := 0; i < extra; i++ {
		slogf("line-%d", i)
	}
	lines, total := runLogSnapshotWithTotal()
	if len(lines) != runLogMaxLines {
		t.Fatalf("ring len = %d, want %d", len(lines), runLogMaxLines)
	}
	if total != int64(extra) {
		t.Fatalf("total = %d, want %d", total, extra)
	}
	if !strings.Contains(lines[len(lines)-1], "line-") {
		t.Fatalf("最后一行异常: %q", lines[len(lines)-1])
	}
}

func testSeq(n int) []seqStep {
	out := make([]seqStep, n)
	for i := range out {
		out[i].X = int32(i)
	}
	return out
}

func TestInsertStepAfter(t *testing.T) {
	seq := testSeq(3)
	out, at := insertStepAfter(seq, seqStep{X: 99}, 1)
	if at != 2 || len(out) != 4 || out[0].X != 0 || out[1].X != 1 || out[2].X != 99 || out[3].X != 2 {
		t.Fatalf("insert after 1 = at %d %v", at, out)
	}
	out, at = insertStepAfter(seq, seqStep{X: 99}, -1)
	if at != 3 || len(out) != 4 || out[3].X != 99 {
		t.Fatalf("insert append = at %d %v", at, out)
	}
	out, at = insertStepAfter(nil, seqStep{X: 7}, 5)
	if at != 0 || len(out) != 1 || out[0].X != 7 {
		t.Fatalf("insert empty = at %d %v", at, out)
	}
}

func TestDeleteStepsAt(t *testing.T) {
	out := deleteStepsAt(testSeq(5), []int{3, 1, 1, 9})
	if len(out) != 3 || out[0].X != 0 || out[1].X != 2 || out[2].X != 4 {
		t.Fatalf("delete = %v", out)
	}
	if got := deleteStepsAt(nil, []int{0}); len(got) != 0 {
		t.Fatalf("delete empty = %v", got)
	}
}

func TestMoveBlock(t *testing.T) {
	seq := testSeq(5)
	out, sel, anchor, moved := moveBlock(seq, []int{1, 2}, 1, -1)
	if !moved || anchor != 0 || len(out) != 5 || out[0].X != 1 || out[1].X != 2 || out[2].X != 0 {
		t.Fatalf("move up = moved %v anchor %d %v", moved, anchor, out)
	}
	if !sel[0] || !sel[1] {
		t.Fatalf("move up sel = %v", sel)
	}
	if _, _, _, moved := moveBlock(out, []int{0, 1}, 0, -1); moved {
		t.Fatal("贴顶再上移不应移动")
	}
	if _, _, _, moved := moveBlock(seq, []int{3, 4}, 3, 1); moved {
		t.Fatal("贴底再下移不应移动")
	}
	out, sel, anchor, moved = moveBlock(seq, []int{0, 2}, 2, 1)
	if !moved || anchor != 3 || out[1].X != 0 || out[2].X != 3 || out[3].X != 2 || !sel[1] || !sel[3] {
		t.Fatalf("move down mixed = moved %v anchor %d %v sel %v", moved, anchor, out, sel)
	}
}
