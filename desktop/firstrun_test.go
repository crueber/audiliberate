package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"audiliberate/internal/audible"
)

func newTestService(t *testing.T) *AppService {
	t.Helper()

	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("XDG_CACHE_HOME", dir)

	cfg := defaultConfig()
	cfg.DBPath = filepath.Join(dir, "audiliberate.db")
	cfg.LibraryDir = filepath.Join(dir, "Audiobooks")
	cfg.WorkDir = filepath.Join(dir, "work")
	cfg.StatePath = filepath.Join(cfg.WorkDir, "state.json")

	svc := NewAppService(cfg)
	if svc.db == nil {
		t.Fatalf("database not open: %s", svc.lastErr)
	}
	t.Cleanup(func() { _ = svc.db.Close() })
	return svc
}

func TestFirstRunRequired(t *testing.T) {
	cases := []struct {
		name    string
		dbOpen  bool
		hasAuth bool
		want    bool
	}{
		{"fresh install", true, false, true},
		{"device registered", true, true, false},
		// No database: the window shows the error, not a sign-in screen that
		// could not save anything anyway.
		{"database unavailable", false, false, false},
		{"database unavailable with auth", false, true, false},
	}
	for _, tc := range cases {
		if got := firstRunRequired(tc.dbOpen, tc.hasAuth); got != tc.want {
			t.Errorf("%s: firstRunRequired(%v, %v) = %v, want %v", tc.name, tc.dbOpen, tc.hasAuth, got, tc.want)
		}
	}
}

func TestResolveDefaultsOnEveryOS(t *testing.T) {
	// The shapes macOS, Linux and Windows produce, so the defaults do not
	// depend on the host running the test.
	cases := []struct {
		name  string
		paths defaultPaths
	}{
		{"linux", defaultPaths{Home: "/home/ada", ConfigDir: "/home/ada/.config", CacheDir: "/home/ada/.cache"}},
		{"macos", defaultPaths{Home: "/Users/ada", ConfigDir: "/Users/ada/Library/Application Support", CacheDir: "/Users/ada/Library/Caches"}},
		{"windows", defaultPaths{Home: `C:\Users\ada`, ConfigDir: `C:\Users\ada\AppData\Roaming`, CacheDir: `C:\Users\ada\AppData\Local`}},
	}
	for _, tc := range cases {
		cfg, warnings := resolveDefaults(tc.paths)
		if len(warnings) != 0 {
			t.Errorf("%s: unexpected warnings: %v", tc.name, warnings)
		}
		if cfg.Marketplace != "us" {
			t.Errorf("%s: marketplace = %q, want us", tc.name, cfg.Marketplace)
		}
		if cfg.Prefer != "best" {
			t.Errorf("%s: prefer = %q, want best", tc.name, cfg.Prefer)
		}
		if cfg.LibraryDir != filepath.Join(tc.paths.Home, "Audiobooks") {
			t.Errorf("%s: library = %q, want a default under home", tc.name, cfg.LibraryDir)
		}
		if !strings.HasPrefix(cfg.DBPath, tc.paths.ConfigDir) {
			t.Errorf("%s: db = %q, want it under the user config dir %q", tc.name, cfg.DBPath, tc.paths.ConfigDir)
		}
		if !strings.HasPrefix(cfg.WorkDir, tc.paths.CacheDir) {
			t.Errorf("%s: staging = %q, want it under the user cache dir %q", tc.name, cfg.WorkDir, tc.paths.CacheDir)
		}
		if cfg.RecentLimit != defaultRecentLimit {
			t.Errorf("%s: recentLimit = %d, want %d", tc.name, cfg.RecentLimit, defaultRecentLimit)
		}
		if cfg.KeepSource {
			t.Errorf("%s: keepSource = true, want false", tc.name)
		}
	}
}

func TestResolveDefaultsWithoutHomeNeverFails(t *testing.T) {
	// A stripped environment (no HOME, no XDG folders) must still produce
	// usable absolute paths and an actionable warning instead of exiting.
	cfg, warnings := resolveDefaults(defaultPaths{})
	if len(warnings) == 0 {
		t.Fatal("a missing home folder should warn the user")
	}
	if !strings.Contains(strings.ToLower(strings.Join(warnings, " ")), "library folder") {
		t.Errorf("warning should say what to fix: %v", warnings)
	}
	for _, path := range []string{cfg.DBPath, cfg.LibraryDir, cfg.WorkDir, cfg.StatePath} {
		if path == "" || !filepath.IsAbs(path) {
			t.Errorf("default path %q is not absolute", path)
		}
	}
}

func TestNormalizeMarketplace(t *testing.T) {
	cases := map[string]string{
		"":         "us",
		"  ":       "us",
		"US":       "us",
		" De ":     "de",
		"uk":       "uk",
		"zz":       "us",
		"nonsense": "us",
	}
	for in, want := range cases {
		if got := normalizeMarketplace(in); got != want {
			t.Errorf("normalizeMarketplace(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEnsureDirsCreatesFoldersAndNeverPanics(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{
		DBPath:     filepath.Join(dir, "config", "audiliberate.db"),
		LibraryDir: filepath.Join(dir, "library", "nested"),
		WorkDir:    filepath.Join(dir, "cache", "work"),
	}
	if warnings := cfg.ensureDirs(); len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	for _, path := range []string{cfg.LibraryDir, cfg.WorkDir, filepath.Dir(cfg.DBPath)} {
		if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
			t.Errorf("folder %q was not created: %v", path, err)
		}
	}

	// A file where a folder should be is the deterministic "unwritable" case.
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	broken := Config{
		DBPath:     cfg.DBPath,
		LibraryDir: filepath.Join(blocker, "Audiobooks"),
		WorkDir:    cfg.WorkDir,
	}
	warnings := broken.ensureDirs()
	if len(warnings) != 1 {
		t.Fatalf("want one warning for the unusable library folder, got %v", warnings)
	}
	if !strings.Contains(warnings[0], "library folder") || !strings.Contains(warnings[0], "Settings") {
		t.Errorf("warning should name the folder and the fix: %q", warnings[0])
	}
}

func TestNormalizeMaplandingAcceptsRealPastes(t *testing.T) {
	const code = "ANgIXYZ123"
	good := []string{
		"https://www.amazon.com/ap/maplanding?openid.oa2.authorization_code=" + code,
		"  https://www.amazon.com/ap/maplanding?openid.oa2.authorization_code=" + code + "  \n",
		"\"https://www.amazon.co.uk/ap/maplanding?openid.oa2.authorization_code=" + code + "\"",
		// Extra query parameters and a different marketplace are fine.
		"https://www.amazon.de/ap/maplanding?ref=foo&openid.oa2.authorization_code=" + code + "&x=1",
	}
	for _, raw := range good {
		got, err := normalizeMaplanding(raw)
		if err != nil {
			t.Errorf("normalizeMaplanding(%q) error: %v", raw, err)
			continue
		}
		if got != code {
			t.Errorf("normalizeMaplanding(%q) = %q, want %q", raw, got, code)
		}
	}
}

func TestNormalizeMaplandingRejectsWithActionableMessage(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "   ", "Paste the address-bar URL"},
		{"wrong page", "https://www.amazon.com/gp/your-account", "doesn't look like the Amazon sign-in page"},
		{"no code", "https://www.amazon.com/ap/maplanding?openid.oa2.authorization_code=", "expired or was already used"},
		{"already used", "https://www.amazon.com/ap/maplanding?error=invalid_request", "expired or was already used"},
	}
	for _, tc := range cases {
		_, err := normalizeMaplanding(tc.in)
		if err == nil {
			t.Errorf("%s: expected an error", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error %q should contain %q", tc.name, err.Error(), tc.want)
		}
	}
}

func TestStateDrivesOnboardingFromTheDatabase(t *testing.T) {
	svc := newTestService(t)

	st := svc.State()
	if !st.FirstRun {
		t.Fatal("an empty database must open the welcome screen")
	}
	if st.AuthOK {
		t.Fatal("an empty database must not report auth")
	}
	if st.LastError != "" {
		t.Fatalf("an empty database is not an error, got %q", st.LastError)
	}
	if st.Marketplace != "us" {
		t.Errorf("marketplace = %q, want the us default", st.Marketplace)
	}

	// A stored device flips the decision without a restart.
	if err := svc.db.SaveAuth(&audible.AuthFile{RefreshToken: "test-token", LocaleCode: "us"}, "us"); err != nil {
		t.Fatalf("SaveAuth: %v", err)
	}
	st = svc.State()
	if st.FirstRun {
		t.Fatal("a registered device must skip the welcome screen")
	}
	if !st.AuthOK {
		t.Fatal("a registered device must report auth")
	}
}
