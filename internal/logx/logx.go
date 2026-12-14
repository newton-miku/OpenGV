// Package logx 提供带时间戳、同时落盘与打到 stdout 的日志。
package logx

import (
	"fmt"
	"os"
	"sync"
	"time"
)

type Logger struct {
	mu   sync.Mutex
	file *os.File
	path string
	echo bool
}

func New(path string, echo bool) *Logger {
	// A controller may never host a session. In particular, do not open
	// the working directory during package initialization.
	return &Logger{echo: echo, path: path}
}

func (l *Logger) Printf(format string, args ...any) {
	if l == nil {
		return
	}
	line := time.Now().Format("15:04:05.000") + " " + fmt.Sprintf(format, args...)
	l.mu.Lock()
	defer l.mu.Unlock()
	if path := l.path; path != "" {
		l.path = ""
		l.file, _ = os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	}
	if l.echo {
		fmt.Println(line)
	}
	if l.file != nil {
		fmt.Fprintln(l.file, line)
	}
}

func (l *Logger) Close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.path = ""
	if l.file != nil {
		l.file.Close()
		l.file = nil
	}
}
