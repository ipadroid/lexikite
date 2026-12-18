//go:build windows

package main

import (
	"os"
	"os/exec"
	"time"
)

// configureTTSCommand：Windows 无 SIGTERM 语义，沿用进程终止（TerminateProcess）。
func configureTTSCommand(command *exec.Cmd) {
	command.WaitDelay = 5 * time.Second
	command.Cancel = func() error {
		if command.Process == nil {
			return nil
		}
		return command.Process.Kill()
	}
}

// terminationSignals：Windows 仅可靠支持 Ctrl+C 的 os.Interrupt。
func terminationSignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}
