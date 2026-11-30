//go:build windows

package app

import (
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

var (
	procIsUserAnAdmin = syscall.NewLazyDLL("shell32.dll").NewProc("IsUserAnAdmin")
	procShellExecuteW = syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW")
)

// isElevated 当前进程是否以管理员身份运行。
// 游戏若以管理员启动，非管理员进程的低级键盘钩子收不到它的按键，热键就会“失灵”。
func isElevated() bool {
	r, _, _ := procIsUserAnAdmin.Call()
	return r != 0
}

func canRelaunchAsAdmin() bool { return true }

// relaunchAsAdmin 通过 UAC 以管理员身份重新启动自己；调用方成功后再退出当前进程。
func relaunchAsAdmin() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	op, err := syscall.UTF16PtrFromString("runas")
	if err != nil {
		return false
	}
	file, err := syscall.UTF16PtrFromString(exe)
	if err != nil {
		return false
	}
	dir, err := syscall.UTF16PtrFromString(filepath.Dir(exe))
	if err != nil {
		return false
	}
	const swShowNormal = 1
	ret, _, _ := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(op)),
		uintptr(unsafe.Pointer(file)),
		0,
		uintptr(unsafe.Pointer(dir)),
		swShowNormal,
	)
	return ret > 32
}
