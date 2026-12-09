package app

import "sync/atomic"

// 输入方式：真实注入（SendInput）或窗口消息（PostMessage）
const (
	inputModeReal    = "real"
	inputModeMessage = "message"
)

const (
	routeReal int32 = iota
	routeMessage
)

var (
	inputRouteVal atomic.Int32
	msgExeVal     atomic.Value // string：消息模式的优先目标进程
	msgPidVal     atomic.Uint32
)

func setInputRouteByName(name string) {
	if name == inputModeMessage {
		inputRouteVal.Store(routeMessage)
		return
	}
	inputRouteVal.Store(routeReal)
}

func inputRouteCurrent() int32 { return inputRouteVal.Load() }

func inputRouteName() string {
	if inputRouteCurrent() == routeMessage {
		return inputModeMessage
	}
	return inputModeReal
}

// setMessageTarget 消息模式的目标进程（来自脚本「输入方式」行的「绑定窗口」）
func setMessageTarget(exe string, pid uint32) {
	msgExeVal.Store(exe)
	msgPidVal.Store(pid)
}

func messageTarget() (string, uint32) {
	exe, _ := msgExeVal.Load().(string)
	return exe, msgPidVal.Load()
}

// messageTargetBound 是否绑定了消息目标进程
func messageTargetBound() bool {
	exe, pid := messageTarget()
	return exe != "" || pid != 0
}

// injectFailHint 注入被拒时给用户看的排查方向
func injectFailHint() string {
	if inputRouteCurrent() == routeMessage {
		return "窗口消息发送失败（目标窗口无效或权限不足）"
	}
	return "SendInput 被拒绝（检查本工具与游戏的权限是否一致）"
}
