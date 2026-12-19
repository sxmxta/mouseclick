package app

import (
	"sync/atomic"
	"time"
)

// OCR 框选遮罩激活期间，主界面的启停 / 录制热键要临时屏蔽，
// 避免误触开始连点；Esc 只由遮罩自己处理，不触发程序急停。
// 遮罩结束后的短暂宽限期用于吞掉 RegisterHotKey 路径排队下来的 WM_HOTKEY。

var (
	ocrOverlayInputBlockedFlag atomic.Bool
	ocrOverlayHotkeyGraceUntil atomic.Int64
)

func ocrOverlayInputBlocked() bool {
	return ocrOverlayInputBlockedFlag.Load()
}

func ocrOverlayBeginInputBlock() {
	ocrOverlayHotkeyGraceUntil.Store(0)
	ocrOverlayInputBlockedFlag.Store(true)
}

func ocrOverlayEndInputBlock() {
	ocrOverlayInputBlockedFlag.Store(false)
	ocrOverlayHotkeyGraceUntil.Store(time.Now().Add(500 * time.Millisecond).UnixNano())
}

func ocrOverlayHotkeySuppressed() bool {
	if ocrOverlayInputBlockedFlag.Load() {
		return true
	}
	until := ocrOverlayHotkeyGraceUntil.Load()
	return until > 0 && time.Now().UnixNano() < until
}
