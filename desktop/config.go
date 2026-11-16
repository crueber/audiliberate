package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"audiliberate/internal/audible"
)

// defaultMarketplace is the storefront a fresh install uses until the user
// picks another one. It is written to disk on the first launch so the setting
// is real and visible rather than an in-memory fallback.
const defaultMarketplace = "us"

// ScheduleConfig is the persisted run schedule.
type ScheduleConfig struct {
	// Enabled turns automatic runs on.
	Enabled bool `json:"enabled"`
	// DailyAt is a local-time "HH:MM" wall clock; empty disables the daily run.
	DailyAt string `json:"dailyAt"`
	// IntervalHours also runs every N hours; 0 disables it.
	IntervalHours int `json:"intervalHours"`
	// RunOnLaunch runs after startup when a slot was missed while closed.
	RunOnLaunch bool `json:"runOnLaunch"`
	// CatchUp allows that missed slot to fire right after startup.
	CatchUp bool `json:"catchUp"`
}

// Config is the persisted app configuration.
type Config struct {
	DBPath      string `json:"dbPath"`
	AuthFile    string `json:"authFile,omitempty"` // import convenience only
	LibraryDir  string `json:"libraryDir"`
	WorkDir     string `json:"workDir"`
	StatePath   string `json:"statePath"`
	Marketplace string `json:"marketplace"`
	Prefer      string `json:"prefer"`
	Naming      string `json:"naming"`

	Schedule ScheduleConfig `json:"schedule"`
	// CloseToTray hides the window instead of quitting when it is closed.
	CloseToTray bool `json:"closeToTray"`
	// Autostart remembers the last autostart choice so a moved binary can be
	// re-registered at login time. The live state lives with the OS.
	Autostart bool `json:"autostart"`

	// Warnings holds short, actionable notes about defaults that could not be
	// applied. They are never persisted; the UI shows them so a missing folder
	// is a message instead of a failed launch.
	Warnings []string `json:"-"`
}

// defaultPaths are the per-OS folders every default is derived from. Keeping
// them in a struct lets the resolution be tested without touching the real
// home folder.
type defaultPaths struct {
	Home      string
	ConfigDir string
	CacheDir  string
}

// osPaths reads the platform folders. Anything the OS cannot report is left
// empty so resolveDefaults can fall back.
func osPaths() defaultPaths {
	var p defaultPaths
	p.Home, _ = os.UserHomeDir()
	p.ConfigDir, _ = os.UserConfigDir()
	p.CacheDir, _ = os.UserCacheDir()
	return p
}

// resolveDefaults builds the zero-configuration config for the given folders.
// Every path is absolute and non-empty and it never fails: a first run must
// reach the window even on a machine with an odd or unset home folder.
// Warnings describe any default that had to fall back.
func resolveDefaults(p defaultPaths) (Config, []string) {
	var warnings []string

	home := p.Home
	if home == "" {
		home = os.TempDir()
		warnings = append(warnings,
			"Your home folder could not be found, so Audiliberate is using a temporary folder. Choose a library folder in Settings.")
	}

	cfgDir := p.ConfigDir
	if cfgDir == "" {
		cfgDir = filepath.Join(home, ".config")
	}
	cacheDir := p.CacheDir
	if cacheDir == "" {
		cacheDir = filepath.Join(home, ".cache")
	}

	c := Config{
		DBPath:      filepath.Join(cfgDir, "audiliberate", "audiliberate.db"),
		AuthFile:    filepath.Join(home, ".audible", "audible.json"),
		LibraryDir:  filepath.Join(home, "Audiobooks"),
		WorkDir:     filepath.Join(cacheDir, "audiliberate", "work"),
		StatePath:   filepath.Join(cacheDir, "audiliberate", "state.json"),
		Marketplace: defaultMarketplace,
		Prefer:      "best",
		Schedule:    defaultSchedule(),
		CloseToTray: true,
		Autostart:   false,
		Warnings:    warnings,
	}
	return c, warnings
}

func configPath() string {
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		return filepath.Join(dir, "audiliberate", "config.json")
	}
	// Same fallback as the defaults, so the config lives next to the database
	// even when the OS cannot report a config folder.
	return filepath.Join(filepath.Dir(defaultConfig().DBPath), "config.json")
}

func defaultConfig() Config {
	c, _ := resolveDefaults(osPaths())
	return c
}

// defaultSchedule mirrors the drop-in replacement for latest.sh: one nightly
// incremental run at 03:30 local time, no interval, catching up after a
// launch that happened while a run was due.
func defaultSchedule() ScheduleConfig {
	return ScheduleConfig{
		Enabled:       true,
		DailyAt:       "03:30",
		IntervalHours: 0,
		RunOnLaunch:   true,
		CatchUp:       true,
	}
}

// normalizeMarketplace lower-cases a storefront code and falls back to the
// default when it is empty or unknown, so a hand-edited config cannot leave
// the app with a marketplace the Audible client rejects.
func normalizeMarketplace(value string) string {
	code := strings.ToLower(strings.TrimSpace(value))
	if _, ok := audible.Marketplaces[code]; ok {
		return code
	}
	return defaultMarketplace
}

func loadConfig() Config {
	c := defaultConfig()
	raw, err := os.ReadFile(configPath())
	if err != nil {
		return c
	}
	// A saved config supersedes the first-run path warnings.
	c.Warnings = nil
	_ = json.Unmarshal(raw, &c)
	d := defaultConfig()
	if c.DBPath == "" {
		c.DBPath = d.DBPath
	}
	if c.LibraryDir == "" {
		c.LibraryDir = d.LibraryDir
	}
	if c.WorkDir == "" {
		c.WorkDir = d.WorkDir
	}
	if c.StatePath == "" {
		c.StatePath = filepath.Join(c.WorkDir, "state.json")
	}
	if c.Prefer == "" {
		c.Prefer = "best"
	}
	c.Marketplace = normalizeMarketplace(c.Marketplace)
	c.Schedule = normalizeSchedule(c.Schedule)
	return c
}

// normalizeSchedule keeps a hand-edited or older config usable: an enabled
// schedule with neither a daily time nor an interval would never fire, so it
// falls back to the default clock, and a negative interval is clamped.
func normalizeSchedule(s ScheduleConfig) ScheduleConfig {
	if s.Enabled && s.DailyAt == "" && s.IntervalHours <= 0 {
		s.DailyAt = defaultSchedule().DailyAt
	}
	if s.IntervalHours < 0 {
		s.IntervalHours = 0
	}
	return s
}

func (c *Config) save() error {
	if err := os.MkdirAll(filepath.Dir(configPath()), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(configPath(), raw, 0o600)
}

// saveDefaults writes the effective defaults on the first launch, so opening
// the app leaves a real config.json with the marketplace and folders already
// chosen. Later launches keep whatever the user saved.
func (c *Config) saveDefaults() error {
	if _, err := os.Stat(configPath()); err == nil {
		return nil
	}
	return c.save()
}

// ensureDirs creates the library, staging and database folders. A missing
// folder is not an error: it is created when possible and otherwise reported
// as a short message the UI can show, so startup never dies over a path.
func (c Config) ensureDirs() []string {
	var warnings []string
	for _, dir := range []struct {
		label string
		path  string
	}{
		{"library folder", c.LibraryDir},
		{"staging folder", c.WorkDir},
		{"config folder", filepath.Dir(c.DBPath)},
	} {
		if dir.path == "" {
			warnings = append(warnings, "No "+dir.label+" is set. Choose one in Settings.")
			continue
		}
		if err := os.MkdirAll(dir.path, 0o755); err != nil {
			warnings = append(warnings, "Audiliberate can't use the "+dir.label+" "+dir.path+" ("+shortError(err)+"). Pick another folder in Settings.")
		}
	}
	return warnings
}

// shortError keeps the part of a filesystem error a person can act on, e.g.
// "permission denied" instead of "mkdir /home/x/Audiobooks: permission denied".
func shortError(err error) string {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err.Error()
	}
	return err.Error()
}
