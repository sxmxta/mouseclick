//go:build windows

package app

import (
	"errors"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

var (
	ocrTestUser32          = syscall.NewLazyDLL("user32.dll")
	ocrTestProcGetWinTextW = ocrTestUser32.NewProc("GetWindowTextW")
	ocrTestProcIsVisible   = ocrTestUser32.NewProc("IsWindowVisible")
	ocrTestProcIsEnabled   = ocrTestUser32.NewProc("IsWindowEnabled")
	ocrTestProcGetWinLong  = ocrTestUser32.NewProc("GetWindowLongPtrW")
)

func ocrTestWindowText(hwnd uintptr) string {
	if hwnd == 0 {
		return ""
	}
	buf := make([]uint16, 512)
	n, _, _ := ocrTestProcGetWinTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:n])
}

func ocrTestWindowVisible(hwnd uintptr) bool {
	r, _, _ := ocrTestProcIsVisible.Call(hwnd)
	return r != 0
}

func ocrTestWindowEnabled(hwnd uintptr) bool {
	r, _, _ := ocrTestProcIsEnabled.Call(hwnd)
	return r != 0
}

func ocrTestWait(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestOCRInitPromptWindow(t *testing.T) {
	hwnd := ocrPromptEnsureWindow()
	if hwnd == 0 {
		t.Skip("当前测试会话无法创建原生提示窗口")
	}
	t.Cleanup(func() {
		ocrPromptCancel()
		atomic.StoreInt32(&ocrPromptCancelRequestedFlag, 0)
	})

	if got := ocrTestWindowText(hwnd); got != ocrPromptWindowTitle {
		t.Fatalf("prompt title = %q, want %q", got, ocrPromptWindowTitle)
	}
	const (
		gwlExStyle      = ^uintptr(19) // -20
		wsExTopmost     = 0x00000008
		wsExToolWindow  = 0x00000080
		pbmGetPos       = 0x0408
		wantWindowStyle = wsExTopmost | wsExToolWindow
	)
	style, _, _ := ocrTestProcGetWinLong.Call(hwnd, gwlExStyle)
	if style&wantWindowStyle != wantWindowStyle {
		t.Fatalf("prompt ex-style = 0x%x, want topmost+toolwindow bits 0x%x", style, wantWindowStyle)
	}

	ocrPromptBegin()
	ocrTestWait(t, "prompt visible", func() bool {
		return ocrTestWindowVisible(hwnd) &&
			ocrTestWindowText(ocrPromptStageHwnd) == "正在初始化 OCR 模块…" &&
			ocrTestWindowText(ocrPromptCloseHwnd) == "取消"
	})

	ocrPromptUpdate(50, "测试阶段", "测试详情")
	ocrTestWait(t, "progress update", func() bool {
		return ocrTestWindowText(ocrPromptStageHwnd) == "测试阶段" &&
			ocrTestWindowText(ocrPromptDetailHwnd) == "测试详情" &&
			ocrPromptSendMessage(ocrPromptProgressHwnd, pbmGetPos, 0, 0) == 50
	})

	ocrPromptFail(errors.New("测试错误信息"))
	ocrTestWait(t, "error state", func() bool {
		return ocrTestWindowVisible(hwnd) &&
			ocrTestWindowText(ocrPromptStageHwnd) == "OCR 模块初始化失败" &&
			ocrTestWindowText(ocrPromptDetailHwnd) == "测试错误信息" &&
			ocrTestWindowText(ocrPromptCloseHwnd) == "关闭" &&
			ocrTestWindowEnabled(ocrPromptCloseHwnd)
	})

	ocrPromptBegin()
	ocrTestWait(t, "prompt running again", func() bool {
		return ocrTestWindowVisible(hwnd) &&
			ocrTestWindowText(ocrPromptStageHwnd) == "正在初始化 OCR 模块…" &&
			ocrTestWindowText(ocrPromptCloseHwnd) == "取消"
	})
	ocrPromptSuccess()
	ocrTestWait(t, "auto close on success", func() bool { return !ocrTestWindowVisible(hwnd) })

	ocrPromptBegin()
	ocrTestWait(t, "prompt visible for cancel", func() bool {
		return ocrTestWindowVisible(hwnd) &&
			ocrTestWindowText(ocrPromptStageHwnd) == "正在初始化 OCR 模块…" &&
			ocrTestWindowText(ocrPromptCloseHwnd) == "取消"
	})
	ocrPromptSendMessage(hwnd, ocrPromptWmCommand, ocrPromptBtnID, 0)
	if !ocrPromptCancelRequested() {
		t.Fatal("clicking cancel should set the cancel flag")
	}
	ocrTestWait(t, "cancel button disabled", func() bool {
		return ocrTestWindowText(ocrPromptCloseHwnd) == "正在取消…" && !ocrTestWindowEnabled(ocrPromptCloseHwnd)
	})

	ocrPromptCancel()
	ocrTestWait(t, "prompt hidden after cancel", func() bool { return !ocrTestWindowVisible(hwnd) })
	atomic.StoreInt32(&ocrPromptCancelRequestedFlag, 0)
}
