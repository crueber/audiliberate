//go:build darwin || linux

package main

import (
	"fmt"
	"os/exec"
	"strconv"
	"syscall"
)

func relaunchAfterExit(targetPath string, isMacApp bool, oldPID int) error {
	var script string
	if isMacApp {
		script = `i=0; while kill -0 "$1" 2>/dev/null && [ "$i" -lt 100 ]; do sleep 0.2; i=$((i+1)); done; open -n "$2" >/dev/null 2>&1 || open "$2" >/dev/null 2>&1`
	} else {
		script = `i=0; while kill -0 "$1" 2>/dev/null && [ "$i" -lt 100 ]; do sleep 0.2; i=$((i+1)); done; exec "$2" >/dev/null 2>&1`
	}
	cmd := exec.Command("/bin/sh", "-c", script, "_", strconv.Itoa(oldPID), targetPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start relaunch helper: %w", err)
	}
	_ = cmd.Process.Release()
	return nil
}
