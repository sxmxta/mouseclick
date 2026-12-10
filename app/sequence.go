package app

import (
	"fmt"
	"math"
	"strings"
)

// 步骤动作类型
const (
	actClick = "click"
	actHold  = "hold"
	actKey   = "key"
	actDrag  = "drag"
	actWheel = "wheel"
	actMove  = "move" // 识图走到坐标
)

// 序列循环方式
const (
	loopOnce    = "once"
	loopCount   = "count"
	loopForever = "forever"
)

func loopModeText(mode string, count int) string {
	switch mode {
	case loopCount:
		return fmt.Sprintf("循环%d次", count)
	case loopForever:
		return "一直循环"
	default:
		return "跑一遍"
	}
}

// insertStepAfter 把 st 插到 after 行之后；after 无效（-1 或越界）时追加到末尾。
// 返回新步骤表和插入位置（0 起）。
func insertStepAfter(seq []seqStep, st seqStep, after int) ([]seqStep, int) {
	at := len(seq)
	if after >= 0 && after < len(seq) {
		at = after + 1
	}
	out := make([]seqStep, len(seq)+1)
	copy(out, seq[:at])
	out[at] = st
	copy(out[at+1:], seq[at:])
	return out, at
}

// deleteStepsAt 删除给定下标的行（下标可乱序/重复），返回剩余步骤
func deleteStepsAt(seq []seqStep, idx []int) []seqStep {
	drop := make([]bool, len(seq))
	for _, k := range idx {
		if k >= 0 && k < len(seq) {
			drop[k] = true
		}
	}
	out := make([]seqStep, 0, len(seq))
	for i, st := range seq {
		if !drop[i] {
			out = append(out, st)
		}
	}
	return out
}

// moveBlock 把选中的行整体上移/下移一格；返回新步骤表、移动后的选中标记和锚点。
// moved=false 表示已经贴边、没有变化。
func moveBlock(seq []seqStep, idx []int, anchor, delta int) (out []seqStep, sel []bool, newAnchor int, moved bool) {
	n := len(seq)
	if delta != -1 && delta != 1 || n == 0 {
		return seq, nil, anchor, false
	}
	out = append([]seqStep{}, seq...)
	sel = make([]bool, n)
	for _, k := range idx {
		if k >= 0 && k < n {
			sel[k] = true
		}
	}
	if anchor < 0 || anchor >= n {
		for k := 0; k < n; k++ {
			if sel[k] {
				anchor = k
				break
			}
		}
	}
	if delta < 0 {
		for i := 1; i < n; i++ {
			if sel[i] && !sel[i-1] {
				out[i], out[i-1] = out[i-1], out[i]
				sel[i], sel[i-1] = sel[i-1], sel[i]
				if anchor == i {
					anchor = i - 1
				} else if anchor == i-1 {
					anchor = i
				}
				moved = true
			}
		}
	} else {
		for i := n - 2; i >= 0; i-- {
			if sel[i] && !sel[i+1] {
				out[i], out[i+1] = out[i+1], out[i]
				sel[i], sel[i+1] = sel[i+1], sel[i]
				if anchor == i {
					anchor = i + 1
				} else if anchor == i+1 {
					anchor = i
				}
				moved = true
			}
		}
	}
	return out, sel, anchor, moved
}

const (
	maxStepRepeat     = 1000
	maxStepDelay      = 60000
	maxStepHold       = 10000
	maxDragSteps      = 60
	maxWheelNotch     = 30
	maxSeqSteps       = 1000
	maxDragPathPoints = 600 // 拖拽轨迹最多保留的采样点
)

// seqPoint 拖拽轨迹上的一个采样点（屏幕坐标）
type seqPoint struct {
	X int32 `json:"x"`
	Y int32 `json:"y"`
}

// seqStep 序列中的一个动作。坐标使用屏幕坐标，-1 表示"不移动，用当前位置"。
type seqStep struct {
	Action  string `json:"action"` // click / hold / key / drag / wheel
	Button  string `json:"button"` // left / middle / right
	Key     string `json:"key"`    // 键盘步骤的按键，如 Ctrl+C、F5、A
	X       int32  `json:"x"`
	Y       int32  `json:"y"`
	X2      int32  `json:"x2"` // 拖拽终点
	Y2      int32  `json:"y2"`
	Param   int    `json:"param"`   // 长按/按键=毫秒，拖拽=步数，滚轮=档数（正上负下）
	DelayMs int    `json:"delayMs"` // 本步执行完后的等待
	Repeat  int    `json:"repeat"`  // 本步重复次数

	// 画面校验：执行后校验区画面变化达到阈值才算生效；失败重试 VerifyRetry 次后停止
	Verify      bool  `json:"verify,omitempty"`
	VerifyX     int32 `json:"verifyX,omitempty"` // 校验区（屏幕坐标）
	VerifyY     int32 `json:"verifyY,omitempty"`
	VerifyW     int32 `json:"verifyW,omitempty"`
	VerifyH     int32 `json:"verifyH,omitempty"`
	VerifyRetry int   `json:"verifyRetry,omitempty"` // 0–3，总尝试 = 1 + VerifyRetry

	// 走到坐标专用：限时秒数，0 = 不限（一直走到到达或用户停止）
	MoveTimeoutSec int `json:"moveTimeoutSec,omitempty"`

	// 拖拽轨迹：录制时按采样点记录的鼠标路径；有轨迹时回放沿轨迹走，
	// 没有时退回 起点→终点 的直线插值（手工步骤/旧配置）
	Path []seqPoint `json:"path,omitempty"`
}

// seqConfig 序列配置
type seqConfig struct {
	Steps          []seqStep `json:"steps"`
	LoopMode       string    `json:"loopMode"` // once / count / forever
	LoopCount      int       `json:"loopCount"`
	LoopGapSec     int       `json:"loopGapSec"`     // 每轮之间等多少秒（0 = 立即；最后一轮不等待）
	MaxDurationSec int       `json:"maxDurationSec"` // 0 = 不限
	MaxClicks      int       `json:"maxClicks"`      // 0 = 不限
	StartDelayMs   int       `json:"startDelayMs"`
}

func (c seqConfig) normalized() seqConfig {
	if len(c.Steps) > maxSeqSteps {
		c.Steps = c.Steps[:maxSeqSteps]
	}
	for i := range c.Steps {
		c.Steps[i] = c.Steps[i].normalized()
	}
	switch c.LoopMode {
	case loopOnce, loopCount, loopForever:
	default:
		c.LoopMode = loopOnce
	}
	if c.LoopCount < 1 {
		c.LoopCount = 1
	}
	if c.LoopCount > 10000 {
		c.LoopCount = 10000
	}
	if c.LoopGapSec < 0 {
		c.LoopGapSec = 0
	}
	if c.LoopGapSec > 3600 {
		c.LoopGapSec = 3600
	}
	if c.MaxDurationSec < 0 {
		c.MaxDurationSec = 0
	}
	if c.MaxDurationSec > 86400 {
		c.MaxDurationSec = 86400
	}
	if c.MaxClicks < 0 {
		c.MaxClicks = 0
	}
	if c.MaxClicks > 100000000 {
		c.MaxClicks = 100000000
	}
	if c.StartDelayMs < 0 {
		c.StartDelayMs = 0
	}
	if c.StartDelayMs > 600000 {
		c.StartDelayMs = 600000
	}
	return c
}

func (s seqStep) normalized() seqStep {
	switch s.Action {
	case actClick, actHold, actKey, actDrag, actWheel, actMove:
	default:
		s.Action = actClick
	}
	s.Button = buttonName(parseButton(s.Button))
	s.X, s.Y = clampCoord(s.X), clampCoord(s.Y)
	s.X2, s.Y2 = clampCoord(s.X2), clampCoord(s.Y2)
	if s.DelayMs < 0 {
		s.DelayMs = 0
	}
	if s.DelayMs > maxStepDelay {
		s.DelayMs = maxStepDelay
	}
	if s.Repeat < 1 {
		s.Repeat = 1
	}
	if s.Repeat > maxStepRepeat {
		s.Repeat = maxStepRepeat
	}

	if s.VerifyX < -32768 {
		s.VerifyX = -32768
	}
	if s.VerifyY < -32768 {
		s.VerifyY = -32768
	}
	if s.VerifyX > 32767 {
		s.VerifyX = 32767
	}
	if s.VerifyY > 32767 {
		s.VerifyY = 32767
	}
	if s.VerifyW < 0 {
		s.VerifyW = 0
	}
	if s.VerifyH < 0 {
		s.VerifyH = 0
	}
	if s.VerifyW > 2000 {
		s.VerifyW = 2000
	}
	if s.VerifyH > 2000 {
		s.VerifyH = 2000
	}
	if s.VerifyRetry < 0 {
		s.VerifyRetry = 0
	}
	if s.VerifyRetry > 3 {
		s.VerifyRetry = 3
	}
	if s.Verify && (s.VerifyW < 4 || s.VerifyH < 4) {
		s.Verify = false // 没框选校验区的勾选不生效
	}
	switch s.Action {
	case actHold:
		if s.Param < 0 {
			s.Param = 0
		}
		if s.Param > maxStepHold {
			s.Param = maxStepHold
		}
	case actKey:
		s.Key = normalizeKeyCombo(s.Key)
		if s.Key == "" {
			s.Key = "A"
		}
		if s.Param < 0 {
			s.Param = 0
		}
		if s.Param > maxStepHold {
			s.Param = maxStepHold
		}
		// 键盘步骤不涉及坐标和鼠标按键，避免旧配置里残留的值干扰列表显示
		s.X, s.Y, s.X2, s.Y2 = -1, -1, -1, -1
		s.Button = buttonName(btnLeft)
	case actDrag:
		if s.Param < 2 {
			s.Param = 12
		}
		if s.Param > maxDragSteps {
			s.Param = maxDragSteps
		}
	case actWheel:
		if s.Param == 0 {
			s.Param = 3
		}
		if s.Param > maxWheelNotch {
			s.Param = maxWheelNotch
		}
		if s.Param < -maxWheelNotch {
			s.Param = -maxWheelNotch
		}
	case actMove:
		// 走到坐标：X/Y 是目标坐标，Param 是到达误差（坐标格数，0=必须精确到目标格）
		if s.Param < 0 {
			s.Param = 0
		}
		if s.Param > 99 {
			s.Param = 99
		}
		if s.MoveTimeoutSec < 0 {
			s.MoveTimeoutSec = 0
		}
		if s.MoveTimeoutSec > 3600 {
			s.MoveTimeoutSec = 3600
		}
		s.Repeat = 1
		s.Button = buttonName(btnLeft)
		s.Key = ""
		s.X2, s.Y2 = -1, -1
		s.Verify = false // 走到坐标自带坐标闭环校验
	default: // click
		if s.Param < 0 {
			s.Param = 0
		}
		if s.Param > maxStepHold {
			s.Param = maxStepHold
		}
	}

	if s.Action == actDrag {
		s.normalizePath()
	} else {
		s.Path = nil // 只有拖拽步骤用轨迹
	}
	return s
}

// normalizePath 清洗拖拽轨迹：夹紧坐标、去连续重复点、超长均匀抽稀（保留首尾），
// 并让起点/终点坐标与轨迹端点保持一致；轨迹不足两个点时清空退回直线插值
func (s *seqStep) normalizePath() {
	if len(s.Path) == 0 {
		return
	}
	path := make([]seqPoint, 0, len(s.Path))
	for _, p := range s.Path {
		x, y := clampScreenCoord(p.X), clampScreenCoord(p.Y)
		if len(path) > 0 && path[len(path)-1].X == x && path[len(path)-1].Y == y {
			continue
		}
		path = append(path, seqPoint{X: x, Y: y})
		if len(path) > 4*maxDragPathPoints {
			break // 防御异常大文件
		}
	}
	if len(path) > maxDragPathPoints {
		step := float64(len(path)-1) / float64(maxDragPathPoints-1)
		thin := make([]seqPoint, 0, maxDragPathPoints)
		for i := 0; i < maxDragPathPoints; i++ {
			thin = append(thin, path[int(math.Round(float64(i)*step))])
		}
		thin[len(thin)-1] = path[len(path)-1]
		path = thin
	}
	if len(path) < 2 {
		s.Path = nil
		return
	}
	s.Path = path
	s.X, s.Y = path[0].X, path[0].Y
	s.X2, s.Y2 = path[len(path)-1].X, path[len(path)-1].Y
}

func clampScreenCoord(v int32) int32 {
	if v < -32768 {
		return -32768
	}
	if v > 32767 {
		return 32767
	}
	return v
}

// seqStepEditedEqual 判断编辑区算出的步骤和已存步骤是否一致（用于切行自动保存是否需要写回）
func seqStepEditedEqual(a, b seqStep) bool {
	if a.Action != b.Action || a.Button != b.Button || a.Key != b.Key ||
		a.X != b.X || a.Y != b.Y || a.X2 != b.X2 || a.Y2 != b.Y2 ||
		a.Param != b.Param || a.DelayMs != b.DelayMs || a.Repeat != b.Repeat ||
		a.Verify != b.Verify || a.VerifyX != b.VerifyX || a.VerifyY != b.VerifyY ||
		a.VerifyW != b.VerifyW || a.VerifyH != b.VerifyH || a.VerifyRetry != b.VerifyRetry ||
		a.MoveTimeoutSec != b.MoveTimeoutSec {
		return false
	}
	if len(a.Path) != len(b.Path) {
		return false
	}
	for i := range a.Path {
		if a.Path[i] != b.Path[i] {
			return false
		}
	}
	return true
}

func clampCoord(v int32) int32 {
	if v < -1 {
		return -1
	}
	if v > 32767 {
		return 32767
	}
	return v
}

// 位置是否有效（-1 表示沿用当前光标）
func (s seqStep) hasPos() bool { return s.X >= 0 && s.Y >= 0 }

func (s seqStep) hasEnd() bool { return s.X2 >= 0 && s.Y2 >= 0 }

func stepButtonLabel(name string) string {
	switch parseButton(name) {
	case btnMiddle:
		return "中键"
	case btnRight:
		return "右键"
	default:
		return "左键"
	}
}

func stepActionLabel(action string) string {
	switch action {
	case actHold:
		return "长按"
	case actKey:
		return "按键"
	case actDrag:
		return "拖拽"
	case actWheel:
		return "滚轮"
	case actMove:
		return "自动走到坐标"
	default:
		return "点击"
	}
}

func (s seqStep) posText() string {
	if !s.hasPos() {
		return "当前位置"
	}
	return fmt.Sprintf("(%d,%d)", s.X, s.Y)
}

// listText 步骤列表中的一行
func (s seqStep) listText(idx int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%02d ", idx+1)
	switch s.Action {
	case actHold:
		fmt.Fprintf(&b, "长按(%s) %s %dms", stepButtonLabel(s.Button), s.posText(), s.Param)
	case actKey:
		fmt.Fprintf(&b, "按键 %s", s.Key)
		if s.Param > 0 {
			fmt.Fprintf(&b, " · 按住%dms", s.Param)
		}
	case actDrag:
		end := "未设终点"
		if s.hasEnd() {
			end = fmt.Sprintf("(%d,%d)", s.X2, s.Y2)
		}
		fmt.Fprintf(&b, "拖拽(%s) %s→%s %d步", stepButtonLabel(s.Button), s.posText(), end, s.Param)
		if len(s.Path) >= 2 {
			fmt.Fprintf(&b, " · 轨迹%d点", len(s.Path))
		}
	case actWheel:
		fmt.Fprintf(&b, "滚轮 %+d档 %s", s.Param, s.posText())
	case actMove:
		fmt.Fprintf(&b, "自动走到 (%d,%d) 误差±%d", s.X, s.Y, s.Param)
		if s.MoveTimeoutSec > 0 {
			fmt.Fprintf(&b, " · 限时%ds", s.MoveTimeoutSec)
		}
	default:
		fmt.Fprintf(&b, "点击(%s) %s", stepButtonLabel(s.Button), s.posText())
	}
	if s.DelayMs > 0 {
		fmt.Fprintf(&b, " · 间隔%dms", s.DelayMs)
	}
	if s.Repeat > 1 {
		fmt.Fprintf(&b, " · ×%d", s.Repeat)
	}
	if s.Verify {
		fmt.Fprintf(&b, " · 校验")
	}
	return b.String()
}

func defaultSeqStep() seqStep {
	return seqStep{
		Action:  actClick,
		Button:  "left",
		X:       -1,
		Y:       -1,
		X2:      -1,
		Y2:      -1,
		Param:   0,
		DelayMs: 50,
		Repeat:  1,
	}
}

func defaultSeqConfig() seqConfig {
	return seqConfig{
		Steps:     []seqStep{},
		LoopMode:  loopOnce,
		LoopCount: 1,
	}
}

// keyPresetNames 「按键」下拉框的候选：常用组合键和单键，也允许手工输入其它名称
func keyPresetNames() []string {
	out := []string{
		"Ctrl+C", "Ctrl+V", "Ctrl+A", "Ctrl+X", "Ctrl+Z", "Ctrl+S", "Ctrl+Enter",
		"Shift+Tab", "Alt+Tab", "Alt+F4", "Esc", "Enter", "Space", "Tab", "Backspace",
		"Delete", "Insert", "Home", "End", "PageUp", "PageDown",
		"Up", "Down", "Left", "Right",
	}
	for i := 1; i <= 12; i++ {
		out = append(out, fmt.Sprintf("F%d", i))
	}
	for c := 'A'; c <= 'Z'; c++ {
		out = append(out, string(c))
	}
	for c := '0'; c <= '9'; c++ {
		out = append(out, string(c))
	}
	return out
}
