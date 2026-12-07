//go:build aimock && windows

package conformance_test

import (
	"os/exec"
	"time"
)

func configureCmdProcessGroup(_ *exec.Cmd) {}

func killCmdProcessGroup(cmd *exec.Cmd, done <-chan error) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
}

func dockerUserArgs() []string {
	return nil
}

func processAlive(_ int) bool {
	return false
}
