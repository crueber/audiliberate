package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSemverAndDevVersions(t *testing.T) {
	if !isNewerVersion("1.0.0", "v1.0.1") {
		t.Fatal("expected 1.0.0 < v1.0.1")
	}
	if !isNewerVersion("v1.0.1", "v1.1.0") {
		t.Fatal("expected v1.0.1 < v1.1.0")
	}
	if !isNewerVersion("v1.0.9", "v2.0.0") {
		t.Fatal("expected v1.0.9 < v2.0.0")
	}
	if !isNewerVersion("v1.0.2-rc.1", "v1.0.2") {
		t.Fatal("expected stable v1.0.2 > prerelease v1.0.2-rc.1")
	}
	if isNewerVersion("v1.0.1", "v1.0.1") {
		t.Fatal("equal versions should not report update available")
	}
	if isNewerVersion("v1.0.2", "v1.0.1") {
		t.Fatal("older release should not report update available")
	}
	if isNewerVersion("0.1.0-dev", "v9.9.9") {
		t.Fatal("dev builds must not trigger update available banner")
	}
	if isNewerVersion("dev", "v9.9.9") || isNewerVersion("v1.0.1-dirty", "v9.9.9") {
		t.Fatal("dev/dirty builds must not trigger update available banner")
	}
	if isNewerVersion("1.0.0", "not-a-version") {
		t.Fatal("malformed tag should not report update available")
	}
}

func TestIsTrustedReleaseURL(t *testing.T) {
	for _, good := range []string{
		"https://github.com/crueber/audiliberate/releases",
		"https://github.com/crueber/audiliberate/releases/latest",
		"https://github.com/crueber/audiliberate/releases/tag/v1.0.2",
	} {
		if !isTrustedReleaseURL(good) {
			t.Fatalf("isTrustedReleaseURL(%q) = false, want true", good)
		}
	}
	for _, bad := range []string{
		"",
		"http://github.com/crueber/audiliberate/releases/latest",
		"https://github.com/someoneelse/audiliberate/releases/latest",
		"https://github.com/crueber/audiliberate/releases/../other",
		"https://evil.example/crueber/audiliberate/releases/latest",
		"javascript:alert(1)",
		"https://user@github.com/crueber/audiliberate/releases/latest",
	} {
		if isTrustedReleaseURL(bad) {
			t.Fatalf("isTrustedReleaseURL(%q) = true, want false", bad)
		}
	}
}

func TestFetchLatestRelease(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/newer":
			_, _ = w.Write([]byte(`{"tag_name":"v1.0.2","html_url":"https://github.com/crueber/audiliberate/releases/tag/v1.0.2","draft":false,"prerelease":false}`))
		case "/untrusted-url":
			_, _ = w.Write([]byte(`{"tag_name":"v1.0.2","html_url":"https://evil.example/payload","draft":false,"prerelease":false}`))
		case "/prerelease":
			_, _ = w.Write([]byte(`{"tag_name":"v2.0.0-beta.1","html_url":"https://github.com/crueber/audiliberate/releases/tag/v2.0.0-beta.1","draft":false,"prerelease":true}`))
		case "/draft":
			_, _ = w.Write([]byte(`{"tag_name":"v2.0.0","html_url":"https://github.com/crueber/audiliberate/releases/tag/v2.0.0","draft":true,"prerelease":false}`))
		case "/bad-json":
			_, _ = w.Write([]byte(`{broken`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	info := fetchLatestRelease(context.Background(), srv.Client(), srv.URL+"/newer", "1.0.1")
	if !info.Checked || !info.Available || info.LatestVersion != "v1.0.2" {
		t.Fatalf("unexpected newer info: %+v", info)
	}
	if info.ReleaseURL != "https://github.com/crueber/audiliberate/releases/tag/v1.0.2" {
		t.Fatalf("ReleaseURL=%q, want v1.0.2 release tag", info.ReleaseURL)
	}

	upToDate := fetchLatestRelease(context.Background(), srv.Client(), srv.URL+"/newer", "v1.0.2")
	if !upToDate.Checked || upToDate.Available {
		t.Fatalf("expected up-to-date result, got %+v", upToDate)
	}

	sanitized := fetchLatestRelease(context.Background(), srv.Client(), srv.URL+"/untrusted-url", "1.0.1")
	if sanitized.ReleaseURL != releasesPageURL {
		t.Fatalf("expected fallback ReleaseURL %q, got %q", releasesPageURL, sanitized.ReleaseURL)
	}

	pre := fetchLatestRelease(context.Background(), srv.Client(), srv.URL+"/prerelease", "1.0.1")
	if !pre.Checked || pre.Available {
		t.Fatalf("prerelease should be ignored, got %+v", pre)
	}

	draft := fetchLatestRelease(context.Background(), srv.Client(), srv.URL+"/draft", "1.0.1")
	if !draft.Checked || draft.Available {
		t.Fatalf("draft should be ignored, got %+v", draft)
	}

	httpErr := fetchLatestRelease(context.Background(), srv.Client(), srv.URL+"/missing", "1.0.1")
	if httpErr.Available || !strings.Contains(httpErr.Error, "HTTP 404") {
		t.Fatalf("expected HTTP 404 error, got %+v", httpErr)
	}

	badJSON := fetchLatestRelease(context.Background(), srv.Client(), srv.URL+"/bad-json", "1.0.1")
	if badJSON.Available || !strings.Contains(badJSON.Error, "parse release payload") {
		t.Fatalf("expected parse error, got %+v", badJSON)
	}
}

func TestConfigCheckUpdatesDefaultsAndPersistence(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)

	cfgDir := filepath.Dir(configPath())
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if rel, err := filepath.Rel(dir, cfgDir); err == nil && !filepath.IsAbs(rel) && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		if err := os.WriteFile(configPath(), []byte(`{"marketplace":"us"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg := loadConfig()
		if !cfg.checkUpdatesEnabled() {
			t.Fatal("legacy config missing checkUpdates should default to enabled")
		}
		cfg.CheckUpdates = boolPtr(false)
		if err := cfg.save(); err != nil {
			t.Fatal(err)
		}
		reloaded := loadConfig()
		if reloaded.checkUpdatesEnabled() {
			t.Fatal("explicit checkUpdates=false did not persist")
		}
	}
}

func TestAppServiceUpdateCheckAndOpenReleaseURL(t *testing.T) {
	origVersion := Version
	Version = "1.0.1"
	t.Cleanup(func() { Version = origVersion })

	svc := newTestService(t)
	called := make(chan string, 1)
	svc.checkUpdateFn = func(_ context.Context, current string) UpdateInfo {
		called <- current
		return UpdateInfo{
			CurrentVersion: current,
			LatestVersion:  "v1.0.2",
			ReleaseURL:     "https://github.com/crueber/audiliberate/releases/tag/v1.0.2",
			Available:      true,
			Checked:        true,
		}
	}

	svc.StartUpdateCheck()
	select {
	case gotVer := <-called:
		if gotVer != "1.0.1" {
			t.Fatalf("checkUpdateFn got version %q, want 1.0.1", gotVer)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("StartUpdateCheck did not run background check")
	}

	// Poll briefly for updateInfo write on State() after checkUpdateFn returns.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st := svc.State(); st.Update != nil && st.Update.Available {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	st := svc.State()
	if st.Update == nil || !st.Update.Available || st.Update.LatestVersion != "v1.0.2" {
		t.Fatalf("expected cached update info in State(), got %+v", st.Update)
	}

	var opened []string
	svc.openReleaseURLFn = func(raw string) error {
		opened = append(opened, raw)
		return nil
	}
	if err := svc.OpenReleaseURL(""); err != nil {
		t.Fatalf("OpenReleaseURL(\"\") failed: %v", err)
	}
	if len(opened) != 1 || opened[0] != "https://github.com/crueber/audiliberate/releases/tag/v1.0.2" {
		t.Fatalf("opened=%v, want cached v1.0.2 URL", opened)
	}
	if err := svc.OpenReleaseURL("https://evil.example/audiliberate/releases"); err == nil {
		t.Fatal("expected OpenReleaseURL to reject untrusted URL")
	}

	// Disabling checkUpdates prevents StartUpdateCheck from running.
	svc2 := newTestService(t)
	svc2.cfg.CheckUpdates = boolPtr(false)
	ran := false
	svc2.checkUpdateFn = func(context.Context, string) UpdateInfo {
		ran = true
		return UpdateInfo{}
	}
	svc2.StartUpdateCheck()
	time.Sleep(50 * time.Millisecond)
	if ran {
		t.Fatal("StartUpdateCheck ran even though checkUpdates is disabled")
	}
}
