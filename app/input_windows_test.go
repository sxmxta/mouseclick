//go:build windows

package app

import (
	"testing"
	"unsafe"
)

func TestInputSizes(t *testing.T) {
	if got, want := unsafe.Sizeof(inputKey{}), unsafe.Sizeof(input{}); got != want {
		t.Fatalf("inputKey size = %d, want %d (must match Win32 INPUT)", got, want)
	}
}

func TestNormalizeKeyCombo(t *testing.T) {
	cases := map[string]string{
		"ctrl+c":       "Ctrl+C",
		"Ctrl+Shift+A": "Ctrl+Shift+A",
		"f5":           "F5",
		"Num+":         "Num+",
		"Ctrl+Num+":    "Ctrl+Num+",
		"shift+tab":    "Shift+Tab",
		"VK41":         "A",
	}
	for in, want := range cases {
		if got := normalizeKeyCombo(in); got != want {
			t.Errorf("normalizeKeyCombo(%q) = %q, want %q", in, got, want)
		}
	}
	for _, bad := range []string{"", "Ctrl+", "Foo+Bar", "Ctrl+Foo"} {
		if keyComboValid(bad) {
			t.Errorf("keyComboValid(%q) = true, want false", bad)
		}
	}
}

func TestKeyDisplayName(t *testing.T) {
	cases := map[uint32]string{
		0x41: "A",
		0xA2: "Ctrl",
		0x0D: "Enter",
		0x6B: "Num+",
		0x7B: "F12",
	}
	for vk, want := range cases {
		if got := keyDisplayName(vk); got != want {
			t.Errorf("keyDisplayName(0x%X) = %q, want %q", vk, got, want)
		}
	}
}

func TestRecorderClickAndKeySteps(t *testing.T) {
	var r recorder
	r.reset()

	// 两次相邻点击：必须各生成一步，不能合并成 Repeat=2
	r.onEvent(recEvDown, btnLeft, 100, 100, 0, 1000)
	r.onEvent(recEvUp, btnLeft, 100, 100, 0, 1030)
	r.onEvent(recEvDown, btnLeft, 100, 100, 0, 1080)
	r.onEvent(recEvUp, btnLeft, 100, 100, 0, 1110)
	if len(r.items) != 2 {
		t.Fatalf("clicks produced %d items, want 2", len(r.items))
	}
	for i, it := range r.items {
		if it.action != actClick || it.repeat != 1 {
			t.Errorf("item %d = %s repeat=%d, want click x1", i, it.action, it.repeat)
		}
	}

	// 右键点击必须保留按键类型，不能退化成左键
	r.onEvent(recEvDown, btnRight, 300, 300, 0, 1500)
	r.onEvent(recEvUp, btnRight, 300, 300, 0, 1530)
	right := r.steps()[len(r.steps())-1]
	if right.Button != "right" {
		t.Fatalf("right click button = %q, want right", right.Button)
	}

	// Ctrl+C：只生成一条组合键步骤
	r.onKeyDown(0xA2, 2000)
	r.onKeyDown(0x43, 2010)
	r.onKeyUp(0x43, 2080)
	r.onKeyUp(0xA2, 2100)
	last := r.items[len(r.items)-1]
	if last.action != actKey || last.key != "Ctrl+C" || last.param != 70 {
		t.Fatalf("key item = %+v, want key Ctrl+C 70ms", last)
	}
	if last.x != -1 || last.y != -1 {
		t.Fatalf("key item coords = (%d,%d), want (-1,-1)", last.x, last.y)
	}

	steps := r.steps()
	if steps[len(steps)-1].Key != "Ctrl+C" {
		t.Fatalf("step key = %q", steps[len(steps)-1].Key)
	}
	if steps[0].Repeat != 1 || steps[1].Repeat != 1 {
		t.Fatalf("steps repeats = %d,%d", steps[0].Repeat, steps[1].Repeat)
	}
}

func TestRecorderSkipsHotkey(t *testing.T) {
	var r recorder
	r.reset()
	r.setSkipKeys(0x77) // F8
	r.onKeyDown(0x77, 100)
	r.onKeyUp(0x77, 130)
	if len(r.items) != 0 {
		t.Fatalf("skip key produced %d items", len(r.items))
	}
}

func TestRecorderDragPath(t *testing.T) {
	var r recorder
	r.reset()
	r.onEvent(recEvDown, btnLeft, 100, 100, 0, 1000)
	r.handleMove(101, 101, 1005) // 距离/时间都太小：不采样
	r.handleMove(130, 130, 1030)
	r.handleMove(160, 130, 1060)
	r.onEvent(recEvUp, btnLeft, 210, 160, 0, 1100)

	steps := r.steps()
	if len(steps) != 1 || steps[0].Action != actDrag {
		t.Fatalf("steps = %+v", steps)
	}
	st := steps[0]
	if len(st.Path) < 3 {
		t.Fatalf("path points = %d, want >=3", len(st.Path))
	}
	if st.Path[0].X != 100 || st.Path[0].Y != 100 ||
		st.Path[len(st.Path)-1].X != 210 || st.Path[len(st.Path)-1].Y != 160 {
		t.Fatalf("path endpoints = %+v", st.Path)
	}
	if st.X != 100 || st.Y != 100 || st.X2 != 210 || st.Y2 != 160 {
		t.Fatalf("drag endpoints = (%d,%d)->(%d,%d)", st.X, st.Y, st.X2, st.Y2)
	}
}

func TestMouseRecordMessageFilter(t *testing.T) {
	if isMouseRecordMessage(0x0200) { // WM_MOUSEMOVE
		t.Fatal("鼠标移动不应走普通录制消息通道（拖拽采样走单独廉价通道）")
	}
	if !isMouseRecordMessage(wmMouseWheel) {
		t.Fatal("滚轮消息应进入录制")
	}
}

func TestMatchHotkeyModifiers(t *testing.T) {
	hotkeyMu.Lock()
	defer hotkeyMu.Unlock()
	oldStart, oldRecord := hotkeyStart, hotkeyRecord
	defer func() {
		hotkeyStart, hotkeyRecord = oldStart, oldRecord
	}()

	// F8 启停，Ctrl+F8 录制
	hotkeyStart = hotkeyBinding{vk: 0x77, active: true}
	hotkeyRecord = hotkeyBinding{vk: 0x77, mod: modControl, active: true}

	cases := []struct {
		name string
		mods uint32
		want int32
	}{
		{"单独 F8", 0, hotkeyID},
		{"Ctrl+F8", modControl, recordHotkeyID},
		{"Ctrl+Shift+F8", modControl | modShift, recordHotkeyID}, // 多按 Shift 仍命中更具体的 Ctrl+F8
		{"Alt+F8", modAlt, hotkeyID},                             // 没按 Ctrl，退回 F8
	}
	for _, c := range cases {
		if _, got := matchHotkey(0x77, c.mods); got != c.want {
			t.Errorf("%s: id = %d, want %d", c.name, got, c.want)
		}
	}
	if _, got := matchHotkey(0x78, 0); got != 0 {
		t.Errorf("F9 未绑定却命中 id=%d", got)
	}
}
