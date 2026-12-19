//go:build !windows

package app

func checkOCRDirectMLRuntime(path string) bool { return false }
