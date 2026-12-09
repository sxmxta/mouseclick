package app

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// 执行日志：内存环形缓冲给日志窗口实时看，同时追加写到配置目录 logs/script.log
const (
	runLogMaxLines = 3000
	runLogMaxBytes = 2 << 20 // 2MB，超过后下次写入轮换成 .old
)

type scriptRunLog struct {
	mu   sync.Mutex
	path string
	buf  []string
}

var scriptLog = &scriptRunLog{}

func (l *scriptRunLog) filePath() string {
	if l.path != "" {
		return l.path
	}
	l.path = filepath.Join(appDataDir(), "logs", "script.log")
	return l.path
}

// slogf 记录一行执行日志（脚本执行、识图、导入导出等）
func slogf(format string, args ...any) {
	scriptLog.mu.Lock()
	defer scriptLog.mu.Unlock()
	now := time.Now()
	line := now.Format("2006-01-02 15:04:05.000 ") + fmt.Sprintf(format, args...)
	scriptLog.buf = append(scriptLog.buf, line)
	if len(scriptLog.buf) > runLogMaxLines {
		scriptLog.buf = append([]string{}, scriptLog.buf[len(scriptLog.buf)-runLogMaxLines:]...)
	}

	path := scriptLog.filePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	if st, err := os.Stat(path); err == nil && st.Size() > runLogMaxBytes {
		_ = os.Rename(path, path+".old")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintln(f, line)
	_ = f.Close()
}

// runLogSnapshot 日志窗口拉取当前内存里的全部日志行
func runLogSnapshot() []string {
	scriptLog.mu.Lock()
	defer scriptLog.mu.Unlock()
	out := make([]string, len(scriptLog.buf))
	copy(out, scriptLog.buf)
	return out
}

// clearScriptLog 清空内存日志和磁盘日志文件
func clearScriptLog() {
	scriptLog.mu.Lock()
	scriptLog.buf = nil
	path := scriptLog.filePath()
	scriptLog.mu.Unlock()
	_ = os.Remove(path)
}

func runLogFilePath() string {
	scriptLog.mu.Lock()
	defer scriptLog.mu.Unlock()
	return scriptLog.filePath()
}

// runStopReasonText 把停止原因码翻译成日志文字
func runStopReasonText(code int32, fail string) string {
	switch code {
	case limitDuration:
		return "已到总时长"
	case limitClicks:
		return "已达执行次数上限"
	case limitEscape:
		return "Esc 急停"
	case limitDone:
		return "序列跑完"
	case limitMoveFail:
		if fail != "" {
			return fail
		}
		return "走到坐标失败"
	case limitStepFail:
		if fail != "" {
			return fail
		}
		return "步骤失败"
	default:
		return "手动停止"
	}
}
