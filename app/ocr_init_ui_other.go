//go:build !windows

package app

// 非 Windows 平台没有图形初始化提示窗口；OCR 初始化仍按相同阶段/标记逻辑运行。
func ocrPromptAvailable() bool                          { return false }
func ocrPromptBegin()                                   {}
func ocrPromptUpdate(percent int, title, detail string) {}
func ocrPromptSuccess()                                 {}
func ocrPromptFail(err error)                           {}
func ocrPromptCancel()                                  {}
func ocrPromptCancelRequested() bool                    { return false }
