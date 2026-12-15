//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

func relaunchAfterExit(targetPath string, _ bool, oldPID int) error {
	ps := `try { Wait-Process -Id ([int]$env:AUDILIBERATE_RELAUNCH_PID) -Timeout 20 -ErrorAction SilentlyContinue } catch {}; Start-Process -FilePath $env:AUDILIBERATE_RELAUNCH_EXE`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", ps)
	cmd.Env = append(os.Environ(),
		"AUDILIBERATE_RELAUNCH_PID="+strconv.Itoa(oldPID),
		"AUDILIBERATE_RELAUNCH_EXE="+targetPath,
	)
	const createNoWindow = 0x08000000
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | createNoWindow,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start relaunch helper: %w", err)
	}
	_ = cmd.Process.Release()
	return nil
}
