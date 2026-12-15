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
const (
	defaultMarketplace = "us"
	defaultRecentLimit = 20
)

// Config is the persisted app configuration.
type Config struct {
	DBPath       string `json:"dbPath"`
	AuthFile     string `json:"authFile,omitempty"` // import convenience only
	LibraryDir   string `json:"libraryDir"`
	WorkDir      string `json:"workDir"`
	StatePath    string `json:"statePath"`
	Marketplace  string `json:"marketplace"`
	Prefer       string `json:"prefer"`
	Naming       string `json:"naming"`
	KeepSource   bool   `json:"keepSource"`
	RecentLimit  int    `json:"recentLimit"`
	CheckUpdates *bool  `json:"checkUpdates,omitempty"`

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
		DBPath:       filepath.Join(cfgDir, "audiliberate", "audiliberate.db"),
		AuthFile:     filepath.Join(home, ".audible", "audible.json"),
		LibraryDir:   filepath.Join(home, "Audiobooks"),
		WorkDir:      filepath.Join(cacheDir, "audiliberate", "work"),
		StatePath:    filepath.Join(cacheDir, "audiliberate", "state.json"),
		Marketplace:  defaultMarketplace,
		Prefer:       "best",
		KeepSource:   false,
		RecentLimit:  defaultRecentLimit,
		CheckUpdates: boolPtr(true),
		Warnings:     warnings,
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

func boolPtr(v bool) *bool {
	return &v
}

func (c Config) checkUpdatesEnabled() bool {
	return c.CheckUpdates == nil || *c.CheckUpdates
}

func defaultConfig() Config {
	c, _ := resolveDefaults(osPaths())
	return c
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
	if c.RecentLimit <= 0 {
		c.RecentLimit = defaultRecentLimit
	}
	c.Marketplace = normalizeMarketplace(c.Marketplace)
	return c
}

func (c *Config) save() error {
	path := configPath()
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(dir, 0o700)
	raw, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".audiliberate-cfg-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(raw); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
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
		perm  os.FileMode
	}{
		{"library folder", c.LibraryDir, 0o755},
		{"staging folder", c.WorkDir, 0o700},
		{"config folder", filepath.Dir(c.DBPath), 0o700},
	} {
		if dir.path == "" {
			warnings = append(warnings, "No "+dir.label+" is set. Choose one in Settings.")
			continue
		}
		if err := os.MkdirAll(dir.path, dir.perm); err != nil {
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
