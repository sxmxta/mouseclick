package app

import (
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

// ---------- 识图寻路的数据模型 ----------

const regionMaxDim = 480

// visionConfig 识图寻路的全局设置：绑定窗口、坐标截图区、走位校准结果。
// 坐标识别统一使用本地 OCR（不再保存字形模板）。
type visionConfig struct {
	Process    string     `json:"process"`            // 目标进程 exe 名（小写保存）
	Pid        uint32     `json:"pid,omitempty"`      // 绑定时进程号，进程名查不到时兜底
	WinTitle   string     `json:"winTitle,omitempty"` // 最近绑定的窗口标题，仅用于界面显示
	RegionX    int32      `json:"regionX"`
	RegionY    int32      `json:"regionY"`
	RegionW    int32      `json:"regionW"`
	RegionH    int32      `json:"regionH"`
	MoveButton string     `json:"moveButton,omitempty"` // 走位点击键：right=右键；空=左键（校准自动探测）
	MoveMode   string     `json:"moveMode,omitempty"`   // 走位方式：空/click=OCR 点击闭环；hold=按住走位（真实输入）
	AnchorX    float64    `json:"anchorX"`
	AnchorY    float64    `json:"anchorY"`
	Matrix     [4]float64 `json:"matrix"` // 屏幕像素增量→坐标增量，行主：[m11 m12; m21 m22]
	Calibrated bool       `json:"calibrated"`
}

func (v visionConfig) normalized() visionConfig {
	v.Process = strings.TrimSpace(v.Process)
	if len(v.Process) > 260 {
		v.Process = v.Process[:260]
	}
	v.WinTitle = strings.TrimSpace(v.WinTitle)
	if len(v.WinTitle) > 260 {
		v.WinTitle = v.WinTitle[:260]
	}
	if v.RegionX < 0 {
		v.RegionX = 0
	}
	if v.RegionY < 0 {
		v.RegionY = 0
	}
	if v.RegionX > 4000 {
		v.RegionX = 4000
	}
	if v.RegionY > 4000 {
		v.RegionY = 4000
	}
	if v.RegionW < 0 {
		v.RegionW = 0
	}
	if v.RegionH < 0 {
		v.RegionH = 0
	}
	if v.RegionW > regionMaxDim {
		v.RegionW = regionMaxDim
	}
	if v.RegionH > regionMaxDim {
		v.RegionH = regionMaxDim
	}
	if v.RegionW < 4 || v.RegionH < 4 {
		v.RegionW, v.RegionH = 0, 0 // 0 表示还没框选
	}

	if !v.Calibrated || !finiteMatrix(v.Matrix) || math.Abs(matrixDet(v.Matrix)) < 1e-6 {
		v.Calibrated = false
		v.Matrix = [4]float64{}
	}
	// 走位按键只认 right（右键走路的部分私服），其余一律回左键
	if strings.EqualFold(v.MoveButton, "right") {
		v.MoveButton = "right"
	} else {
		v.MoveButton = ""
	}
	// 走位方式：默认点击闭环；只有显式 hold 才用按住走位
	if strings.EqualFold(strings.TrimSpace(v.MoveMode), "hold") {
		v.MoveMode = "hold"
	} else {
		v.MoveMode = ""
	}
	return v
}

// moveModeHold 是否使用按住走位（仅真实输入；消息模式会退回逐点点击）。
func (v visionConfig) moveModeHold() bool {
	return v.MoveMode == "hold"
}

// moveButton 走位点击用的鼠标键：校准自动探测出右键就存 right，默认左键
func (v visionConfig) moveButton() clickButton {
	if strings.EqualFold(v.MoveButton, "right") {
		return btnRight
	}
	return btnLeft
}

func finiteMatrix(m [4]float64) bool {
	for _, x := range m {
		if math.IsNaN(x) || math.IsInf(x, 0) || math.Abs(x) > 2 {
			return false
		}
	}
	return true
}

func matrixDet(m [4]float64) float64 {
	return m[0]*m[3] - m[1]*m[2]
}

func (v visionConfig) regionReady() bool {
	return v.RegionW >= 4 && v.RegionH >= 4
}

// worldToScreen 目标坐标差 → 相对角色锚点的屏幕像素偏移
func (v visionConfig) worldToScreen(dx, dy float64) (px, py float64, ok bool) {
	det := matrixDet(v.Matrix)
	if math.Abs(det) < 1e-6 {
		return 0, 0, false
	}
	inv := [4]float64{
		v.Matrix[3] / det, -v.Matrix[1] / det,
		-v.Matrix[2] / det, v.Matrix[0] / det,
	}
	return inv[0]*dx + inv[1]*dy, inv[2]*dx + inv[3]*dy, true
}

// parseCoordText 从 OCR 文本里取前两段连续数字作为 X/Y（允许中间夹冒号、空格等分隔符）
func parseCoordText(text string) (x, y int32, ok bool) {
	var runs []string
	var cur strings.Builder
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c >= '0' && c <= '9' {
			cur.WriteByte(c)
			continue
		}
		if cur.Len() > 0 {
			runs = append(runs, cur.String())
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		runs = append(runs, cur.String())
	}
	if len(runs) < 2 {
		return 0, 0, false
	}
	parse := func(s string) (int32, bool) {
		if len(s) == 0 || len(s) > 6 {
			return 0, false
		}
		var v int32
		for i := 0; i < len(s); i++ {
			v = v*10 + int32(s[i]-'0')
		}
		if v < 0 || v > 32767 {
			return 0, false
		}
		return v, true
	}
	x, okX := parse(runs[0])
	y, okY := parse(runs[1])
	if !okX || !okY {
		return 0, 0, false
	}
	return x, y, true
}

// normalizeCoordOCRText 把 OCR 文本里的全角数字/冒号转成半角，去掉空格。
func normalizeGlyphInput(s string) string {
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "　", "")
	return strings.Map(func(r rune) rune {
		switch r {
		case '０', '１', '２', '３', '４', '５', '６', '７', '８', '９':
			return '0' + (r - '０')
		case '：':
			return ':'
		case '，':
			return ','
		case '．':
			return '.'
		}
		return r
	}, s)
}

var lastVisionDump atomic.Int64

// dumpVisionFail 识别失败时把当时截图存到 logs/vision_fail.png（最多 5 秒一张），
// 用于对照“为什么认不出/认错”，也方便离线复现
func dumpVisionFail(img *image.Gray) {
	now := time.Now().Unix()
	last := lastVisionDump.Load()
	if now-last < 5 || !lastVisionDump.CompareAndSwap(last, now) {
		return
	}
	dir := filepath.Join(appDataDir(), "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	path := filepath.Join(dir, "vision_fail.png")
	f, err := os.Create(path)
	if err != nil {
		return
	}
	_ = png.Encode(f, img)
	f.Close()
	slogf("识别失败截图已保存：%s", path)
}
