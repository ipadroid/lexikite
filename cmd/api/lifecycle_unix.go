//go:build !windows

package main

import (
	"os"
	"os/exec"
	"syscall"
	"time"
)

// configureTTSCommand 在 ctx 取消时向本地 TTS 子进程发 SIGTERM，而不是默认的 SIGKILL，
// 并给进程 WaitDelay 时间自行退出（超时后 Go 再强制结束）。
func configureTTSCommand(command *exec.Cmd) {
	command.WaitDelay = 5 * time.Second
	command.Cancel = func() error {
		if command.Process == nil {
			return nil
		}
		return command.Process.Signal(syscall.SIGTERM)
	}
}

func terminationSignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGTERM}
}
