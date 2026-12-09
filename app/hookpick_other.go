//go:build !windows

package app

// 非 Windows 平台不支持框选坐标区

type regionPickInfo struct {
	Stage  int
	X1, Y1 int32
	X2, Y2 int32
	Done   bool
}

func beginRegionPick() bool { return false }

func pollRegionPick() (regionPickInfo, bool) { return regionPickInfo{}, false }

func endRegionPick() {}
