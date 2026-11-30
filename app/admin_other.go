//go:build !windows

package app

func isElevated() bool { return false }

func canRelaunchAsAdmin() bool { return false }

func relaunchAsAdmin() bool { return false }
