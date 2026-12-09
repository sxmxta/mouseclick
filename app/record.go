package app

import (
	"sync"
	"sync/atomic"
)

// 录制参数：与手工编辑的步骤表共用同一套数据模型
const (
	recMaxDelayMs   = 60000 // 单步最长间隔
	recWheelMergeMs = 400   // 同向滚轮合并档数
	recDragStepMs   = 25    // 与执行器的每步耗时一致，用来把拖拽时长换算成步数
	recDragMinPx    = 5     // 位移小于该值算点击
	recMinHoldMs    = 10

	recDragSampleMs = 15 // 拖拽轨迹采样：最短时间间隔
	recDragSamplePx = 3  // 拖拽轨迹采样：最短移动距离
)

// recItem 录制得到的一步，结束时再转换成 seqStep
type recItem struct {
	button  clickButton
	action  string
	key     string
	x, y    int32
	x2, y2  int32
	param   int
	delayMs int
	repeat  int
	path    []seqPoint // 拖拽轨迹采样点
	at      uint32     // 该动作结束的时刻（钩子时间戳，毫秒）
}

// recKeyPending 一个已按下、还没抬起的按键
type recKeyPending struct {
	at   uint32
	mods []uint32
}

// recorder 录制状态机：点击 / 滚轮 / 按键生成步骤；拖拽额外按采样点记录鼠标轨迹。
type recorder struct {
	mu      sync.Mutex
	items   []recItem
	lastEnd uint32
	down    bool
	downBtn clickButton
	downX   int32
	downY   int32
	downAt  uint32
	wheelAt uint32

	path         []seqPoint // 当前拖拽的轨迹采样
	lastSampleAt uint32     // 上一个采样点的时间 / 位置
	lastSampleX  int32
	lastSampleY  int32
	dragSample   atomic.Bool // 是否正在拖拽采样（钩子回调每帧先看它，避免无谓拷贝）

	heldMods  map[uint32]bool
	keyDownAt map[uint32]*recKeyPending
	skipVK    map[uint32]bool
}

func (r *recorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items = nil
	r.lastEnd = 0
	r.down = false
	r.wheelAt = 0
	r.path = nil
	r.dragSample.Store(false)
	r.heldMods = map[uint32]bool{}
	r.keyDownAt = map[uint32]*recKeyPending{}
}

// wantsDragSample 钩子回调的廉价判断：只有在拖拽中才需要处理鼠标移动
func (r *recorder) wantsDragSample() bool {
	return r != nil && r.dragSample.Load()
}

// setSkipKeys 录制期间忽略这些键：启停 / 录制热键本身不能被录进步骤，
// 否则每次停止录制都会多出一条莫名其妙的按键。
func (r *recorder) setSkipKeys(vks ...uint32) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.skipVK = map[uint32]bool{}
	for _, vk := range vks {
		if vk != 0 {
			r.skipVK[vk] = true
		}
	}
}

// steps 把录制结果转成步骤表
func (r *recorder) steps() []seqStep {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]seqStep, 0, len(r.items))
	for _, it := range r.items {
		st := seqStep{
			Action:  it.action,
			Button:  buttonName(it.button),
			Key:     it.key,
			X:       it.x,
			Y:       it.y,
			X2:      it.x2,
			Y2:      it.y2,
			Param:   it.param,
			DelayMs: it.delayMs,
			Repeat:  it.repeat,
		}
		if it.action == actDrag && len(it.path) >= 2 {
			st.Path = append([]seqPoint{}, it.path...)
		}
		out = append(out, st)
	}
	return out
}

// 录制事件类型，由平台层换算成具体消息
const (
	recEvDown = iota
	recEvUp
	recEvWheel
)

func tickGap(from, to uint32) int32 {
	d := to - from // 无符号相减，回绕时仍然正确
	if d > 0x7fffffff {
		return 0
	}
	return int32(d)
}

func abs32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// onEvent 钩子回调里调用，只做记录，不碰界面
func (r *recorder) onEvent(kind int, btn clickButton, x, y int32, notches int, at uint32) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	switch kind {
	case recEvDown:
		if r.down { // 丢了抬起事件时，按上一次按下收尾
			return
		}
		r.down = true
		r.downBtn = btn
		r.downX, r.downY, r.downAt = x, y, at
		r.wheelAt = 0
		// 开始拖拽轨迹采样：先记下起点
		r.path = append(r.path[:0], seqPoint{X: x, Y: y})
		r.lastSampleAt, r.lastSampleX, r.lastSampleY = at, x, y
		r.dragSample.Store(true)

	case recEvUp:
		if !r.down || btn != r.downBtn {
			return
		}
		r.down = false
		r.dragSample.Store(false)
		dur := tickGap(r.downAt, at)
		delay := r.delayAt(r.downAt)
		dx, dy := x-r.downX, y-r.downY
		if abs32(dx) <= recDragMinPx && abs32(dy) <= recDragMinPx {
			// 原地按下抬起：点击，按下时长取实际值
			item := recItem{
				button:  r.downBtn,
				action:  actClick,
				x:       r.downX,
				y:       r.downY,
				param:   clampInt(int(dur), recMinHoldMs, maxStepHold),
				delayMs: int(delay),
				repeat:  1,
				at:      at,
			}
			// 每次点击各记一步，不合并成重复次数：回放时才能按原来的节奏逐下执行
			r.items = append(r.items, item)
			r.lastEnd = at
			r.path = nil
			return
		}
		// 带位移：拖拽。收尾补上抬起位置，保留真实轨迹
		if len(r.path) == 0 {
			r.path = append(r.path, seqPoint{X: r.downX, Y: r.downY})
		}
		last := r.path[len(r.path)-1]
		if last.X != x || last.Y != y {
			r.path = append(r.path, seqPoint{X: x, Y: y})
		}
		item := recItem{
			button:  r.downBtn,
			action:  actDrag,
			x:       r.downX,
			y:       r.downY,
			x2:      x,
			y2:      y,
			param:   clampInt(int(dur)/recDragStepMs, 2, maxDragSteps),
			delayMs: int(delay),
			repeat:  1,
			path:    append([]seqPoint{}, r.path...),
			at:      at,
		}
		r.items = append(r.items, item)
		r.lastEnd = at
		r.path = nil

	case recEvWheel:
		if notches == 0 {
			return
		}
		if len(r.items) > 0 {
			last := &r.items[len(r.items)-1]
			sameDir := (last.param > 0) == (notches > 0)
			if last.action == actWheel && sameDir && tickGap(r.wheelAt, at) <= recWheelMergeMs {
				last.param = clampInt(last.param+notches, -maxWheelNotch, maxWheelNotch)
				last.at = at
				r.lastEnd = at
				r.wheelAt = at
				return
			}
		}
		item := recItem{
			button:  btnLeft,
			action:  actWheel,
			x:       x,
			y:       y,
			param:   clampInt(notches, -maxWheelNotch, maxWheelNotch),
			delayMs: int(r.delayAt(at)),
			repeat:  1,
			at:      at,
		}
		r.items = append(r.items, item)
		r.lastEnd = at
		r.wheelAt = at
	}
}

// handleMove 拖拽中的鼠标移动：按时间/距离节流采样，记录真实轨迹
func (r *recorder) handleMove(x, y int32, at uint32) {
	if r == nil || !r.dragSample.Load() {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.down {
		return
	}
	if len(r.path) >= 4*maxDragPathPoints {
		return // 防御异常长的拖拽，归一化时还会抽稀
	}
	dx := abs32(x - r.lastSampleX)
	dy := abs32(y - r.lastSampleY)
	if dx == 0 && dy == 0 {
		return
	}
	// 距离近且时间没到 → 跳过；距离明显（快速甩动）则立即采样
	if tickGap(r.lastSampleAt, at) < recDragSampleMs && dx < 2*recDragSamplePx && dy < 2*recDragSamplePx {
		return
	}
	r.path = append(r.path, seqPoint{X: x, Y: y})
	r.lastSampleAt, r.lastSampleX, r.lastSampleY = at, x, y
}

// onKeyDown 键盘钩子回调：修饰键只更新按住状态，普通键等到抬起时才成步，
// 这样按下时长、组合键（Ctrl+C）都能完整还原。
func (r *recorder) onKeyDown(vk uint32, at uint32) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.skipVK[vk] {
		return
	}
	if isModifierVK(vk) {
		r.heldMods[vk] = true
		return
	}
	if _, ok := r.keyDownAt[vk]; ok {
		return // 按住不放产生的重复按下只记一次
	}
	mods := make([]uint32, 0, len(r.heldMods))
	for m := range r.heldMods {
		mods = append(mods, m)
	}
	r.keyDownAt[vk] = &recKeyPending{at: at, mods: mods}
}

// onKeyUp 键盘钩子回调：一次按下 / 抬起生成一条「按键」步骤，间隔按按下时刻算
func (r *recorder) onKeyUp(vk uint32, at uint32) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.skipVK[vk] {
		return
	}
	if isModifierVK(vk) {
		delete(r.heldMods, vk)
		return
	}
	pending := r.keyDownAt[vk]
	if pending == nil {
		return
	}
	delete(r.keyDownAt, vk)
	hold := clampInt(int(tickGap(pending.at, at)), recMinHoldMs, maxStepHold)
	delay := r.delayAt(pending.at)
	r.items = append(r.items, recItem{
		action:  actKey,
		key:     keyComboDisplay(pending.mods, vk),
		x:       -1,
		y:       -1,
		x2:      -1,
		y2:      -1,
		param:   hold,
		delayMs: delay,
		repeat:  1,
		at:      at,
	})
	r.lastEnd = at
}

// delayAt 计算与上一步结束之间的间隔
func (r *recorder) delayAt(now uint32) int {
	if len(r.items) == 0 {
		return 0
	}
	return clampInt(int(tickGap(r.lastEnd, now)), 0, recMaxDelayMs)
}

// dropLastClickInside 停止录制时，去掉落在本窗口内的结尾点击（多半是点了「停止」）
func (r *recorder) dropLastClickInside(inside func(x, y int32) bool) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.items) == 0 || inside == nil {
		return false
	}
	last := r.items[len(r.items)-1]
	if last.action != actClick || !inside(last.x, last.y) {
		return false
	}
	r.items = r.items[:len(r.items)-1]
	r.lastEnd = 0
	if len(r.items) > 0 {
		r.lastEnd = r.items[len(r.items)-1].at
	}
	return true
}
