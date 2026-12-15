package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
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

func TestParseSHA256Sums(t *testing.T) {
	goodHash := strings.Repeat("ab", 32)
	goodHash2 := strings.Repeat("CD", 32)
	raw := []byte(fmt.Sprintf(`
# comment
%s  ./audiliberate-desktop_1.0.4_macos_universal.zip
%s *audiliberate-desktop_1.0.4_linux_amd64.AppImage
short  bad.zip
%s  ../escape.zip
%s  sub/dir.zip
`, goodHash, goodHash2, goodHash, goodHash))

	sums := parseSHA256Sums(raw)
	if len(sums) != 2 {
		t.Fatalf("parsed %d entries, want 2: %+v", len(sums), sums)
	}
	if sums["audiliberate-desktop_1.0.4_macos_universal.zip"] != goodHash {
		t.Fatalf("unexpected macOS hash: %q", sums["audiliberate-desktop_1.0.4_macos_universal.zip"])
	}
	if sums["audiliberate-desktop_1.0.4_linux_amd64.AppImage"] != strings.ToLower(goodHash2) {
		t.Fatalf("unexpected linux hash: %q", sums["audiliberate-desktop_1.0.4_linux_amd64.AppImage"])
	}
}

func TestSelectPlatformAssetAndDownloadURLTrust(t *testing.T) {
	base := "https://github.com/crueber/audiliberate/releases/download/v1.0.4/"
	assets := []githubReleaseAsset{
		{Name: "SHA256SUMS", Size: 512, BrowserDownloadURL: base + "SHA256SUMS"},
		{Name: "audiliberate-desktop_1.0.4_macos_universal.zip", Size: 100, BrowserDownloadURL: base + "audiliberate-desktop_1.0.4_macos_universal.zip"},
		{Name: "audiliberate-desktop_1.0.4_linux_amd64.AppImage", Size: 200, BrowserDownloadURL: base + "audiliberate-desktop_1.0.4_linux_amd64.AppImage"},
		{Name: "audiliberate-desktop_1.0.4_windows_amd64.zip", Size: 300, BrowserDownloadURL: base + "audiliberate-desktop_1.0.4_windows_amd64.zip"},
	}

	for _, tc := range []struct {
		goos, goarch string
		want         string
	}{
		{"darwin", "arm64", "audiliberate-desktop_1.0.4_macos_universal.zip"},
		{"darwin", "amd64", "audiliberate-desktop_1.0.4_macos_universal.zip"},
		{"linux", "amd64", "audiliberate-desktop_1.0.4_linux_amd64.AppImage"},
		{"windows", "amd64", "audiliberate-desktop_1.0.4_windows_amd64.zip"},
		{"linux", "arm64", ""},
	} {
		pkg, sums := selectPlatformAsset("v1.0.4", tc.goos, tc.goarch, assets)
		if tc.want == "" {
			if pkg != nil || sums != nil {
				t.Fatalf("expected nil asset for %s/%s, got %+v", tc.goos, tc.goarch, pkg)
			}
			continue
		}
		if pkg == nil || sums == nil || pkg.Name != tc.want {
			t.Fatalf("%s/%s: got (%+v, %+v), want %q", tc.goos, tc.goarch, pkg, sums, tc.want)
		}
	}

	evilAssets := []githubReleaseAsset{
		{Name: "SHA256SUMS", Size: 512, BrowserDownloadURL: base + "SHA256SUMS"},
		{Name: "audiliberate-desktop_1.0.4_macos_universal.zip", Size: 100, BrowserDownloadURL: "https://evil.example/payload.zip"},
	}
	if pkg, sums := selectPlatformAsset("v1.0.4", "darwin", "arm64", evilAssets); pkg != nil || sums != nil {
		t.Fatalf("expected untrusted asset URL to be rejected, got (%+v, %+v)", pkg, sums)
	}
}

func TestDetectInstallTarget(t *testing.T) {
	writable := func(string) bool { return true }
	readOnly := func(string) bool { return false }

	tgt, reason := detectInstallTarget("darwin", "/Applications/Audiliberate.app/Contents/MacOS/audiliberate", "", writable)
	if reason != "" || tgt.kind != installMacApp || tgt.path != "/Applications/Audiliberate.app" || tgt.dir != "/Applications" {
		t.Fatalf("darwin writable app: got (%+v, %q)", tgt, reason)
	}
	if _, r := detectInstallTarget("darwin", "/Applications/Audiliberate.app/Contents/MacOS/audiliberate", "", readOnly); r == "" {
		t.Fatal("expected read-only darwin /Applications to disable auto-update")
	}
	if _, r := detectInstallTarget("darwin", "/Volumes/audiliberate/audiliberate.app/Contents/MacOS/audiliberate", "", writable); !strings.Contains(r, "/Applications") {
		t.Fatalf("expected /Volumes DMG notice, got %q", r)
	}
	if _, r := detectInstallTarget("darwin", "/private/var/folders/x/AppTranslocation/ABC/d/audiliberate.app/Contents/MacOS/audiliberate", "", writable); !strings.Contains(r, "/Applications") {
		t.Fatalf("expected AppTranslocation notice, got %q", r)
	}
	if _, r := detectInstallTarget("darwin", "/tmp/bin/audiliberate", "", writable); r == "" {
		t.Fatal("expected plain darwin binary outside .app to disable auto-update")
	}

	tgt, reason = detectInstallTarget("linux", "/tmp/.mount_abc/usr/bin/audiliberate", "/home/u/bin/Audiliberate.AppImage", writable)
	if reason != "" || tgt.kind != installLinuxAppImage || tgt.path != "/home/u/bin/Audiliberate.AppImage" {
		t.Fatalf("linux writable AppImage: got (%+v, %q)", tgt, reason)
	}
	if _, r := detectInstallTarget("linux", "/usr/bin/audiliberate", "", writable); r == "" {
		t.Fatal("expected non-AppImage linux install to disable auto-update")
	}
	if _, r := detectInstallTarget("linux", "/tmp/.mount_abc/usr/bin/audiliberate", "/opt/Audiliberate.AppImage", readOnly); r == "" {
		t.Fatal("expected read-only AppImage dir to disable auto-update")
	}

	tgt, reason = detectInstallTarget("windows", filepath.FromSlash("C:/Users/me/AppData/Local/Audiliberate/audiliberate.exe"), "", writable)
	if reason != "" || tgt.kind != installWindowsExe {
		t.Fatalf("windows writable exe: got (%+v, %q)", tgt, reason)
	}
	if _, r := detectInstallTarget("windows", filepath.FromSlash("C:/Program Files/Audiliberate/audiliberate.exe"), "", readOnly); r == "" {
		t.Fatal("expected read-only Program Files to disable auto-update")
	}
}

func TestDownloadAndVerifyAsset(t *testing.T) {
	payload := bytes.Repeat([]byte("AUDILIBERATE-UPDATE-BYTES-"), 1024)
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	const assetName = "audiliberate-desktop_1.0.4_linux_amd64.AppImage"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sums":
			_, _ = fmt.Fprintf(w, "%s  ./%s\n", hexSum, assetName)
		case "/sums-missing":
			_, _ = fmt.Fprintf(w, "%s  ./other-file.zip\n", hexSum)
		case "/asset":
			_, _ = w.Write(payload)
		case "/tampered":
			bad := append([]byte(nil), payload...)
			bad[0] ^= 0xff
			_, _ = w.Write(bad)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	dst := filepath.Join(dir, assetName)
	var phases []string
	err := downloadAndVerifyAsset(context.Background(), srv.Client(), srv.URL+"/sums", srv.URL+"/asset", assetName, int64(len(payload)), dst, func(p UpdateProgress) {
		phases = append(phases, p.Phase)
	})
	if err != nil {
		t.Fatalf("downloadAndVerifyAsset valid: %v", err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("downloaded payload mismatch (err=%v len=%d)", err, len(got))
	}
	joined := strings.Join(phases, ",")
	if !strings.Contains(joined, "checksums") || !strings.Contains(joined, "downloading") || !strings.Contains(joined, "verifying") {
		t.Fatalf("expected checksums/downloading/verifying phases, got %v", phases)
	}

	tamperedDst := filepath.Join(dir, "tampered.AppImage")
	if err := downloadAndVerifyAsset(context.Background(), srv.Client(), srv.URL+"/sums", srv.URL+"/tampered", assetName, int64(len(payload)), tamperedDst, nil); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch error, got %v", err)
	}
	if _, err := os.Stat(tamperedDst); !os.IsNotExist(err) {
		t.Fatalf("tampered temp file was not deleted: %v", err)
	}

	if err := downloadAndVerifyAsset(context.Background(), srv.Client(), srv.URL+"/sums-missing", srv.URL+"/asset", assetName, int64(len(payload)), filepath.Join(dir, "missing.AppImage"), nil); err == nil {
		t.Fatal("expected error when asset missing from SHA256SUMS")
	}
}

func makeZipFile(t *testing.T, path string, entries []struct {
	name    string
	body    []byte
	mode    os.FileMode
	symlink string
}) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		mode := e.mode
		if e.symlink != "" {
			mode |= os.ModeSymlink
		} else if mode == 0 {
			mode = 0o644
		}
		hdr.SetMode(mode)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if e.symlink != "" {
			if _, err := w.Write([]byte(e.symlink)); err != nil {
				t.Fatal(err)
			}
		} else if _, err := w.Write(e.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestExtractZipSafeRejectsTraversalAndSymlinkEscape(t *testing.T) {
	dir := t.TempDir()

	travZip := filepath.Join(dir, "trav.zip")
	makeZipFile(t, travZip, []struct {
		name    string
		body    []byte
		mode    os.FileMode
		symlink string
	}{
		{name: "../escape.txt", body: []byte("bad")},
	})
	if err := extractZipSafe(travZip, filepath.Join(dir, "out1")); err == nil {
		t.Fatal("expected path traversal zip entry to fail")
	}

	absZip := filepath.Join(dir, "abs.zip")
	makeZipFile(t, absZip, []struct {
		name    string
		body    []byte
		mode    os.FileMode
		symlink string
	}{
		{name: "/tmp/abs.txt", body: []byte("bad")},
	})
	if err := extractZipSafe(absZip, filepath.Join(dir, "out2")); err == nil {
		t.Fatal("expected absolute zip entry to fail")
	}

	symZip := filepath.Join(dir, "sym.zip")
	makeZipFile(t, symZip, []struct {
		name    string
		body    []byte
		mode    os.FileMode
		symlink string
	}{
		{name: "app/link", symlink: "../../outside"},
	})
	if err := extractZipSafe(symZip, filepath.Join(dir, "out3")); err == nil {
		t.Fatal("expected escaping symlink zip entry to fail")
	}

	goodZip := filepath.Join(dir, "good.zip")
	makeZipFile(t, goodZip, []struct {
		name    string
		body    []byte
		mode    os.FileMode
		symlink string
	}{
		{name: "Audiliberate.app/Contents/Info.plist", body: []byte("<plist/>"), mode: 0o644},
		{name: "Audiliberate.app/Contents/MacOS/audiliberate", body: []byte("bin"), mode: 0o755},
		{name: "Audiliberate.app/Contents/MacOS/alias", symlink: "audiliberate"},
	})
	outGood := filepath.Join(dir, "out4")
	if err := extractZipSafe(goodZip, outGood); err != nil {
		t.Fatalf("extractZipSafe valid failed: %v", err)
	}
	fi, err := os.Stat(filepath.Join(outGood, "Audiliberate.app", "Contents", "MacOS", "audiliberate"))
	if err != nil || fi.Mode().Perm()&0o100 == 0 {
		t.Fatalf("expected executable bit preserved, err=%v mode=%v", err, fi.Mode())
	}
}

func TestApplyUpdateAssetAllPlatforms(t *testing.T) {
	t.Run("mac_app_atomic_swap_and_rollback", func(t *testing.T) {
		dir := t.TempDir()
		appPath := filepath.Join(dir, "Audiliberate.app")
		oldExe := filepath.Join(appPath, "Contents", "MacOS", "audiliberate")
		if err := os.MkdirAll(filepath.Dir(oldExe), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(oldExe, []byte("old-binary"), 0o755); err != nil {
			t.Fatal(err)
		}

		// Bad archive missing Info.plist must leave old bundle untouched.
		badZip := filepath.Join(dir, "bad.zip")
		makeZipFile(t, badZip, []struct {
			name    string
			body    []byte
			mode    os.FileMode
			symlink string
		}{
			{name: "audiliberate.app/Contents/MacOS/audiliberate", body: []byte("new-binary"), mode: 0o755},
		})
		badStage, _ := os.MkdirTemp(dir, ".stage-bad-*")
		if err := applyUpdateAsset(installTarget{kind: installMacApp, path: appPath, dir: dir}, badZip, badStage); err == nil {
			t.Fatal("expected invalid .app archive without Info.plist to fail")
		}
		if b, err := os.ReadFile(oldExe); err != nil || string(b) != "old-binary" {
			t.Fatalf("old bundle was modified on failed update: err=%v data=%q", err, b)
		}

		// Valid .app zip swaps atomically.
		goodZip := filepath.Join(dir, "good.zip")
		makeZipFile(t, goodZip, []struct {
			name    string
			body    []byte
			mode    os.FileMode
			symlink string
		}{
			{name: "audiliberate.app/Contents/Info.plist", body: []byte("<plist/>"), mode: 0o644},
			{name: "audiliberate.app/Contents/MacOS/audiliberate", body: []byte("new-binary"), mode: 0o755},
		})
		stageDir, _ := os.MkdirTemp(dir, ".stage-good-*")
		if err := applyUpdateAsset(installTarget{kind: installMacApp, path: appPath, dir: dir}, goodZip, stageDir); err != nil {
			t.Fatalf("applyUpdateAsset(macApp): %v", err)
		}
		if b, err := os.ReadFile(oldExe); err != nil || string(b) != "new-binary" {
			t.Fatalf("expected updated mac binary, got err=%v data=%q", err, b)
		}
	})

	t.Run("linux_appimage", func(t *testing.T) {
		dir := t.TempDir()
		targetPath := filepath.Join(dir, "Audiliberate.AppImage")
		if err := os.WriteFile(targetPath, []byte("old"), 0o755); err != nil {
			t.Fatal(err)
		}

		validImg := filepath.Join(dir, "downloaded.AppImage")
		hdr := []byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0, 'A', 'I', 0x02, 0, 0, 0, 0, 0}
		if err := os.WriteFile(validImg, append(hdr, []byte("payload")...), 0o600); err != nil {
			t.Fatal(err)
		}
		stageDir, _ := os.MkdirTemp(dir, ".stage-linux-*")
		if err := applyUpdateAsset(installTarget{kind: installLinuxAppImage, path: targetPath, dir: dir}, validImg, stageDir); err != nil {
			t.Fatalf("applyUpdateAsset(AppImage): %v", err)
		}
		fi, err := os.Stat(targetPath)
		if err != nil || fi.Mode().Perm()&0o100 == 0 {
			t.Fatalf("AppImage missing executable bit: err=%v mode=%v", err, fi.Mode())
		}
	})

	t.Run("windows_exe", func(t *testing.T) {
		dir := t.TempDir()
		exePath := filepath.Join(dir, "audiliberate.exe")
		if err := os.WriteFile(exePath, []byte("MZold"), 0o755); err != nil {
			t.Fatal(err)
		}
		winZip := filepath.Join(dir, "win.zip")
		makeZipFile(t, winZip, []struct {
			name    string
			body    []byte
			mode    os.FileMode
			symlink string
		}{
			{name: "audiliberate.exe", body: []byte("MZnew-pe-binary"), mode: 0o755},
		})
		stageDir, _ := os.MkdirTemp(dir, ".stage-win-*")
		if err := applyUpdateAsset(installTarget{kind: installWindowsExe, path: exePath, dir: dir}, winZip, stageDir); err != nil {
			t.Fatalf("applyUpdateAsset(windows): %v", err)
		}
		if b, err := os.ReadFile(exePath); err != nil || string(b) != "MZnew-pe-binary" {
			t.Fatalf("expected updated exe, got err=%v data=%q", err, b)
		}
		if b, err := os.ReadFile(exePath + ".old"); err != nil || string(b) != "MZold" {
			t.Fatalf("expected .old backup, got err=%v data=%q", err, b)
		}
	})
}

func TestAppServiceInstallUpdateLifecycleAndGuards(t *testing.T) {
	svc := newTestService(t)
	if err := svc.InstallUpdate(); err == nil {
		t.Fatal("expected error when no update cached")
	}

	svc.mu.Lock()
	svc.updateInfo = &UpdateInfo{
		CurrentVersion:     "1.0.3",
		LatestVersion:      "v1.0.4",
		Available:          true,
		CanAutoUpdate:      false,
		AutoUpdateDisabled: "Install folder is not writable",
	}
	svc.mu.Unlock()
	if err := svc.InstallUpdate(); err == nil || !strings.Contains(err.Error(), "not writable") {
		t.Fatalf("expected disabled reason error, got %v", err)
	}

	svc.mu.Lock()
	svc.updateInfo.CanAutoUpdate = true
	svc.updateInfo.AutoUpdateDisabled = ""
	svc.updateInfo.AssetName = "audiliberate-desktop_1.0.4_macos_universal.zip"
	svc.running = true
	svc.mu.Unlock()
	if err := svc.InstallUpdate(); err == nil || !strings.Contains(err.Error(), "active operation") {
		t.Fatalf("expected active operation guard, got %v", err)
	}
	svc.mu.Lock()
	svc.running = false
	svc.mu.Unlock()

	failOnce := true
	quitCalled := make(chan struct{}, 1)
	svc.installUpdateFn = func(_ context.Context, info UpdateInfo, onProgress func(UpdateProgress)) error {
		if failOnce {
			failOnce = false
			return errors.New("network dropped")
		}
		onProgress(UpdateProgress{Phase: "downloading", BytesDone: 10, BytesTotal: 10})
		return nil
	}
	svc.quitAppFn = func() {
		quitCalled <- struct{}{}
	}

	if err := svc.InstallUpdate(); err == nil || !strings.Contains(err.Error(), "network dropped") {
		t.Fatalf("expected injected install failure, got %v", err)
	}
	// Failure must clear updating flag so user can retry.
	if err := svc.InstallUpdate(); err != nil {
		t.Fatalf("retry InstallUpdate failed: %v", err)
	}
	select {
	case <-quitCalled:
	case <-time.After(2 * time.Second):
		t.Fatal("quitAppFn was not invoked after successful update")
	}
}
