//go:build windows

package app

import "sync"

// regionPicker 框选坐标区用的极简鼠标钩子接收器：等一次左键拖拽的起点和终点。
// 完成状态由界面定时器轮询取走，不在钩子回调里做界面操作。
type regionPicker struct {
	mu    sync.Mutex
	stage int // 1 等按下，2 等抬起，3 完成
	x1    int32
	y1    int32
	x2    int32
	y2    int32
	done  bool
}

type regionPickInfo struct {
	Stage  int
	X1, Y1 int32
	X2, Y2 int32
	Done   bool
}

var (
	pickerMu     sync.Mutex
	pickerActive *regionPicker
)

func currentRegionPicker() *regionPicker {
	pickerMu.Lock()
	defer pickerMu.Unlock()
	return pickerActive
}

// beginRegionPick 安装接收器并挂全局鼠标钩子；返回 false 表示钩子装不上
func beginRegionPick() bool {
	p := &regionPicker{stage: 1}
	pickerMu.Lock()
	pickerActive = p
	pickerMu.Unlock()
	if !startMouseHook() {
		pickerMu.Lock()
		pickerActive = nil
		pickerMu.Unlock()
		return false
	}
	return true
}

// pollRegionPick 取当前进度；active=false 表示没有在框选
func pollRegionPick() (regionPickInfo, bool) {
	p := currentRegionPicker()
	if p == nil {
		return regionPickInfo{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return regionPickInfo{
		Stage: p.stage,
		X1:    p.x1,
		Y1:    p.y1,
		X2:    p.x2,
		Y2:    p.y2,
		Done:  p.done,
	}, true
}

// endRegionPick 结束框选并卸载钩子
func endRegionPick() {
	pickerMu.Lock()
	pickerActive = nil
	pickerMu.Unlock()
	stopMouseHook()
}

// handleMouseHook 只关心左键按下 / 抬起，用来取拖拽框的两个角
func (p *regionPicker) handleMouseHook(msg uint32, ev *msllHook) {
	if ev == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	switch msg {
	case wmLButtonDn:
		if p.stage == 1 {
			p.x1, p.y1 = ev.pt.x, ev.pt.y
			p.stage = 2
		}
	case wmLButtonUp:
		if p.stage == 2 {
			p.x2, p.y2 = ev.pt.x, ev.pt.y
			p.stage = 3
			p.done = true
		}
	}
}
