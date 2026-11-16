package main

import (
	"os"
	"path/filepath"
	"runtime"
)

// Version is stamped at build time with -ldflags "-X main.Version=...".
var Version = "0.1.0-dev"

// SystemInfo is the small, non-secret status payload shown by the UI.
type SystemInfo struct {
	OS          string `json:"os"`
	Arch        string `json:"arch"`
	Version     string `json:"version"`
	ConfigDir   string `json:"configDir"`
	MediaEngine string `json:"mediaEngine"`
	Audible     string `json:"audible"`
}

// SystemService exposes read-only application information to the frontend.
type SystemService struct{}

// Info returns build and runtime information. It never returns tokens or keys.
func (s *SystemService) Info() SystemInfo {
	cfg, _ := os.UserConfigDir()
	if cfg != "" {
		cfg = filepath.Join(cfg, "audiliberate")
	}
	return SystemInfo{
		OS:          runtime.GOOS,
		Arch:        runtime.GOARCH,
		Version:     Version,
		ConfigDir:   cfg,
		MediaEngine: "AAX + AAXC decrypt, pure Go (real voucher validated)",
		Audible:     "built-in client (no audible-cli dependency)",
	}
}
