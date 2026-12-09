//go:build windows

package app

import (
	"syscall"
	"unsafe"
)

var procMessageBoxW = user32DLL.NewProc("MessageBoxW")

// confirmAction 原生是否确认框；默认按钮在“否”，防误清空
func confirmAction(title, text string) bool {
	t, _ := syscall.UTF16PtrFromString(title)
	b, _ := syscall.UTF16PtrFromString(text)
	const (
		mbYesNo      = 0x00000004
		mbIconQuest  = 0x00000020
		mbDefButton2 = 0x00000100
		idYes        = 6
	)
	r, _, _ := procMessageBoxW.Call(0,
		uintptr(unsafe.Pointer(b)),
		uintptr(unsafe.Pointer(t)),
		mbYesNo|mbIconQuest|mbDefButton2)
	return r == idYes
}
