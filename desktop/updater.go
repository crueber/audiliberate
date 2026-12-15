package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"audiliberate/internal/audible"
)

const (
	latestReleaseAPIURL     = "https://api.github.com/repos/crueber/audiliberate/releases/latest"
	releasesPageURL         = "https://github.com/crueber/audiliberate/releases/latest"
	updateCheckTimeout      = 8 * time.Second
	updateDownloadTimeout   = 10 * time.Minute
	maxReleaseResponseBytes = 512 * 1024
	maxChecksumsBytes       = 64 * 1024
	maxUpdateAssetBytes     = 256 << 20 // 256 MiB cap on installer asset
	maxZipExtractBytes      = 512 << 20 // 512 MiB cap on uncompressed archive size
	updateCopyBufferSize    = 256 * 1024
)

// UpdateInfo describes the result of checking GitHub Releases against the running build.
type UpdateInfo struct {
	CurrentVersion     string `json:"currentVersion"`
	LatestVersion      string `json:"latestVersion,omitempty"`
	ReleaseURL         string `json:"releaseUrl,omitempty"`
	AssetName          string `json:"assetName,omitempty"`
	AssetURL           string `json:"assetUrl,omitempty"`
	AssetSize          int64  `json:"assetSize,omitempty"`
	ChecksumsURL       string `json:"checksumsUrl,omitempty"`
	CanAutoUpdate      bool   `json:"canAutoUpdate"`
	AutoUpdateDisabled string `json:"autoUpdateDisabled,omitempty"`
	Available          bool   `json:"available"`
	IsDevBuild         bool   `json:"isDevBuild,omitempty"`
	Checked            bool   `json:"checked"`
	Error              string `json:"error,omitempty"`
}

// UpdateProgress reports live stages and byte counts during in-app self-update.
type UpdateProgress struct {
	Phase      string `json:"phase"`
	BytesDone  int64  `json:"bytesDone"`
	BytesTotal int64  `json:"bytesTotal"`
	Message    string `json:"message,omitempty"`
}

type githubReleasePayload struct {
	TagName    string               `json:"tag_name"`
	HTMLURL    string               `json:"html_url"`
	Draft      bool                 `json:"draft"`
	Prerelease bool                 `json:"prerelease"`
	Assets     []githubReleaseAsset `json:"assets"`
}

type githubReleaseAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type installKind int

const (
	installNone installKind = iota
	installMacApp
	installLinuxAppImage
	installWindowsExe
)

type installTarget struct {
	kind installKind
	path string // .app bundle dir (macOS), .AppImage path (Linux), or .exe path (Windows)
	dir  string // writable parent directory holding path
}

func checkForLatestRelease(ctx context.Context, currentVersion string) UpdateInfo {
	return fetchLatestRelease(ctx, nil, latestReleaseAPIURL, currentVersion)
}

func fetchLatestRelease(ctx context.Context, client *http.Client, endpoint, currentVersion string) UpdateInfo {
	return fetchLatestReleaseForPlatform(ctx, client, endpoint, currentVersion, runtime.GOOS, runtime.GOARCH, detectCurrentInstallTarget)
}

func fetchLatestReleaseForPlatform(
	ctx context.Context,
	client *http.Client,
	endpoint, currentVersion, goos, goarch string,
	detectTarget func() (installTarget, string),
) UpdateInfo {
	info := UpdateInfo{
		CurrentVersion: currentVersion,
		IsDevBuild:     isDevVersion(currentVersion),
	}

	if client == nil {
		client = &http.Client{
			Timeout: updateCheckTimeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return fmt.Errorf("too many redirects")
				}
				if !strings.EqualFold(req.URL.Scheme, "https") || !isTrustedUpdateAPIHost(req.URL.Hostname()) {
					return fmt.Errorf("untrusted update redirect host")
				}
				return nil
			},
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		info.Error = audible.RedactURLError(err).Error()
		return info
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	uaVer := strings.TrimSpace(currentVersion)
	if uaVer == "" {
		uaVer = "dev"
	}
	req.Header.Set("User-Agent", "Audiliberate/"+uaVer)

	resp, err := client.Do(req)
	if err != nil {
		info.Error = audible.RedactURLError(err).Error()
		return info
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReleaseResponseBytes+1))
	if err != nil {
		info.Error = audible.RedactURLError(err).Error()
		return info
	}
	if len(body) > maxReleaseResponseBytes {
		info.Error = "release response exceeded size limit"
		return info
	}
	if resp.StatusCode != http.StatusOK {
		info.Error = fmt.Sprintf("update check failed (HTTP %d)", resp.StatusCode)
		return info
	}

	var rel githubReleasePayload
	if err := json.Unmarshal(body, &rel); err != nil {
		info.Error = fmt.Sprintf("parse release payload: %v", err)
		return info
	}

	info.Checked = true
	if rel.Draft || rel.Prerelease || strings.TrimSpace(rel.TagName) == "" {
		return info
	}

	info.LatestVersion = normalizeTagVersion(rel.TagName)
	info.ReleaseURL = releasesPageURL
	if isTrustedReleaseURL(rel.HTMLURL) {
		info.ReleaseURL = strings.TrimSpace(rel.HTMLURL)
	}
	info.Available = isNewerVersion(currentVersion, rel.TagName)
	if !info.Available {
		return info
	}

	asset, checksums := selectPlatformAsset(rel.TagName, goos, goarch, rel.Assets)
	if asset == nil || checksums == nil {
		info.AutoUpdateDisabled = fmt.Sprintf("No automatic update package found for %s/%s — download from GitHub", goos, goarch)
		return info
	}
	info.AssetName = asset.Name
	info.AssetURL = strings.TrimSpace(asset.BrowserDownloadURL)
	info.AssetSize = asset.Size
	info.ChecksumsURL = strings.TrimSpace(checksums.BrowserDownloadURL)

	if detectTarget != nil {
		_, reason := detectTarget()
		if reason != "" {
			info.AutoUpdateDisabled = reason
			return info
		}
	}
	info.CanAutoUpdate = true
	return info
}

func expectedDesktopAssetName(tag, goos, goarch string) string {
	ver := strings.TrimSpace(tag)
	ver = strings.TrimPrefix(ver, "v")
	ver = strings.TrimPrefix(ver, "V")
	if ver == "" {
		return ""
	}
	switch goos {
	case "darwin":
		return fmt.Sprintf("audiliberate-desktop_%s_macos_universal.zip", ver)
	case "linux":
		if goarch == "amd64" {
			return fmt.Sprintf("audiliberate-desktop_%s_linux_amd64.AppImage", ver)
		}
	case "windows":
		if goarch == "amd64" {
			return fmt.Sprintf("audiliberate-desktop_%s_windows_amd64.zip", ver)
		}
	}
	return ""
}

func selectPlatformAsset(tag, goos, goarch string, assets []githubReleaseAsset) (*githubReleaseAsset, *githubReleaseAsset) {
	wantName := expectedDesktopAssetName(tag, goos, goarch)
	if wantName == "" {
		return nil, nil
	}
	var pkg, sums *githubReleaseAsset
	for i := range assets {
		a := &assets[i]
		if !isTrustedReleaseDownloadURL(a.BrowserDownloadURL) {
			continue
		}
		switch a.Name {
		case wantName:
			pkg = a
		case "SHA256SUMS":
			sums = a
		}
	}
	if pkg == nil || sums == nil {
		return nil, nil
	}
	return pkg, sums
}

func detectCurrentInstallTarget() (installTarget, string) {
	exe, err := os.Executable()
	if err != nil {
		return installTarget{}, "Cannot locate running executable — download the update from GitHub"
	}
	if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
		exe = resolved
	}
	return detectInstallTarget(runtime.GOOS, exe, os.Getenv("APPIMAGE"), isDirWritable)
}

func detectInstallTarget(goos, exePath, appImageEnv string, dirWritable func(string) bool) (installTarget, string) {
	if dirWritable == nil {
		dirWritable = isDirWritable
	}
	cleanExe := filepath.Clean(strings.TrimSpace(exePath))
	switch goos {
	case "darwin":
		macosDir := filepath.Dir(cleanExe)
		contentsDir := filepath.Dir(macosDir)
		appBundle := filepath.Dir(contentsDir)
		if filepath.Base(macosDir) != "MacOS" || filepath.Base(contentsDir) != "Contents" || !strings.EqualFold(filepath.Ext(appBundle), ".app") {
			return installTarget{}, "In-app updates require the packaged Audiliberate.app bundle"
		}
		if strings.HasPrefix(appBundle, "/Volumes/") || strings.Contains(appBundle, "/AppTranslocation/") {
			return installTarget{}, "Move Audiliberate.app to /Applications to enable in-app updates"
		}
		parent := filepath.Dir(appBundle)
		if !dirWritable(parent) {
			return installTarget{}, "Install folder is not writable — download the update from GitHub"
		}
		return installTarget{kind: installMacApp, path: appBundle, dir: parent}, ""
	case "linux":
		appImage := filepath.Clean(strings.TrimSpace(appImageEnv))
		if appImage == "." || appImage == "" {
			return installTarget{}, "Installed via system package — update from GitHub Releases or your package manager"
		}
		parent := filepath.Dir(appImage)
		if !dirWritable(parent) {
			return installTarget{}, "AppImage folder is not writable — download the update from GitHub"
		}
		return installTarget{kind: installLinuxAppImage, path: appImage, dir: parent}, ""
	case "windows":
		if !strings.EqualFold(filepath.Ext(cleanExe), ".exe") {
			return installTarget{}, "In-app updates require the packaged Windows executable"
		}
		parent := filepath.Dir(cleanExe)
		if !dirWritable(parent) {
			return installTarget{}, "Install folder requires administrator privileges — download the installer from GitHub"
		}
		return installTarget{kind: installWindowsExe, path: cleanExe, dir: parent}, ""
	default:
		return installTarget{}, fmt.Sprintf("In-app updates are not supported on %s", goos)
	}
}

func isDirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".audiliberate-writecheck-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func cleanupStaleOldBinary() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
		exe = resolved
	}
	oldPath := exe + ".old"
	if _, err := os.Stat(oldPath); err == nil {
		_ = os.Remove(oldPath)
	}
}

func isTrustedUpdateAPIHost(host string) bool {
	return strings.EqualFold(host, "api.github.com") || strings.EqualFold(host, "github.com")
}

func isTrustedAssetDownloadHost(host string) bool {
	return isTrustedUpdateAPIHost(host) ||
		strings.EqualFold(host, "objects.githubusercontent.com") ||
		strings.EqualFold(host, "release-assets.githubusercontent.com") ||
		strings.EqualFold(host, "github-releases.githubusercontent.com")
}

func isTrustedReleaseURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Hostname(), "github.com") || u.User != nil {
		return false
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == ".." {
			return false
		}
	}
	return u.Path == "/crueber/audiliberate/releases" || strings.HasPrefix(u.Path, "/crueber/audiliberate/releases/")
}

func isTrustedReleaseDownloadURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Hostname(), "github.com") || u.User != nil {
		return false
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == ".." {
			return false
		}
	}
	return strings.HasPrefix(u.Path, "/crueber/audiliberate/releases/download/")
}

func newUpdateDownloadClient() *http.Client {
	return &http.Client{
		Timeout: updateDownloadTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many redirects")
			}
			if !strings.EqualFold(req.URL.Scheme, "https") || req.URL.User != nil || !isTrustedAssetDownloadHost(req.URL.Hostname()) {
				return fmt.Errorf("untrusted asset redirect host")
			}
			return nil
		},
	}
}

func parseSHA256Sums(data []byte) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		hashHex := strings.ToLower(fields[0])
		if len(hashHex) != 64 {
			continue
		}
		if _, err := hex.DecodeString(hashHex); err != nil {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		name = strings.TrimPrefix(name, "./")
		if name == "" || name == ".." || strings.ContainsAny(name, `/\`) {
			continue
		}
		out[name] = hashHex
	}
	return out
}

func installReleaseUpdate(ctx context.Context, info UpdateInfo, onProgress func(UpdateProgress)) error {
	return installReleaseUpdateWith(ctx, nil, detectCurrentInstallTarget, false, relaunchAfterExit, info, onProgress)
}

func installReleaseUpdateWith(
	ctx context.Context,
	client *http.Client,
	detectTarget func() (installTarget, string),
	skipURLCheck bool,
	relaunchFn func(targetPath string, isMacApp bool, oldPID int) error,
	info UpdateInfo,
	onProgress func(UpdateProgress),
) error {
	if !info.Available {
		return fmt.Errorf("no newer update is available")
	}
	if !info.CanAutoUpdate {
		if info.AutoUpdateDisabled != "" {
			return fmt.Errorf("%s", info.AutoUpdateDisabled)
		}
		return fmt.Errorf("automatic updates are not available for this installation")
	}
	if strings.TrimSpace(info.AssetName) == "" || strings.ContainsAny(info.AssetName, `/\`) || info.AssetName == ".." {
		return fmt.Errorf("invalid release asset name")
	}
	if !skipURLCheck {
		if !isTrustedReleaseDownloadURL(info.AssetURL) || !isTrustedReleaseDownloadURL(info.ChecksumsURL) {
			return fmt.Errorf("refusing to download update from untrusted URL")
		}
	}
	target, reason := detectTarget()
	if reason != "" {
		return fmt.Errorf("%s", reason)
	}
	if client == nil {
		client = newUpdateDownloadClient()
	}

	stageDir, err := os.MkdirTemp(target.dir, ".audiliberate-update-*")
	if err != nil {
		return fmt.Errorf("create update staging dir: %w", err)
	}
	cleanStage := true
	defer func() {
		if cleanStage {
			_ = os.RemoveAll(stageDir)
		}
	}()

	downloadedPath := filepath.Join(stageDir, info.AssetName)
	if err := downloadAndVerifyAsset(ctx, client, info.ChecksumsURL, info.AssetURL, info.AssetName, info.AssetSize, downloadedPath, onProgress); err != nil {
		return err
	}

	if onProgress != nil {
		onProgress(UpdateProgress{Phase: "installing", BytesDone: info.AssetSize, BytesTotal: info.AssetSize, Message: "Installing update…"})
	}
	if err := applyUpdateAsset(target, downloadedPath, stageDir); err != nil {
		return err
	}
	if relaunchFn != nil {
		if err := relaunchFn(target.path, target.kind == installMacApp, os.Getpid()); err != nil {
			return fmt.Errorf("relaunch updated app: %w", err)
		}
	}
	return nil
}

func downloadAndVerifyAsset(
	ctx context.Context,
	client *http.Client,
	checksumsURL, assetURL, assetName string,
	expectedSize int64,
	dstPath string,
	onProgress func(UpdateProgress),
) error {
	emitProgress := func(p UpdateProgress) {
		if onProgress != nil {
			onProgress(p)
		}
	}
	emitProgress(UpdateProgress{Phase: "checksums", Message: "Fetching SHA256SUMS…"})

	sumReq, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumsURL, nil)
	if err != nil {
		return fmt.Errorf("fetch SHA256SUMS: %w", audible.RedactURLError(err))
	}
	sumReq.Header.Set("User-Agent", "Audiliberate/"+strings.TrimSpace(Version))
	sumResp, err := client.Do(sumReq)
	if err != nil {
		return fmt.Errorf("fetch SHA256SUMS: %w", audible.RedactURLError(err))
	}
	sumBody, sumReadErr := io.ReadAll(io.LimitReader(sumResp.Body, maxChecksumsBytes+1))
	_ = sumResp.Body.Close()
	if sumReadErr != nil {
		return fmt.Errorf("read SHA256SUMS: %w", audible.RedactURLError(sumReadErr))
	}
	if len(sumBody) > maxChecksumsBytes {
		return fmt.Errorf("SHA256SUMS exceeded size limit")
	}
	if sumResp.StatusCode != http.StatusOK {
		return fmt.Errorf("SHA256SUMS request failed (HTTP %d)", sumResp.StatusCode)
	}
	sums := parseSHA256Sums(sumBody)
	wantHash, ok := sums[assetName]
	if !ok {
		return fmt.Errorf("SHA256SUMS does not list %s", assetName)
	}

	assetReq, err := http.NewRequestWithContext(ctx, http.MethodGet, assetURL, nil)
	if err != nil {
		return fmt.Errorf("download update: %w", audible.RedactURLError(err))
	}
	assetReq.Header.Set("User-Agent", "Audiliberate/"+strings.TrimSpace(Version))
	resp, err := client.Do(assetReq)
	if err != nil {
		return fmt.Errorf("download update: %w", audible.RedactURLError(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("update download failed (HTTP %d)", resp.StatusCode)
	}
	if resp.ContentLength > maxUpdateAssetBytes {
		return fmt.Errorf("update asset exceeds %d MiB limit", maxUpdateAssetBytes>>20)
	}

	total := expectedSize
	if resp.ContentLength > 0 {
		total = resp.ContentLength
	}

	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("create staged update: %w", err)
	}
	cleanupFile := func(e error) error {
		_ = out.Close()
		_ = os.Remove(dstPath)
		return e
	}

	hasher := sha256.New()
	buf := make([]byte, updateCopyBufferSize)
	var written int64
	lastReport := time.Now()
	emitProgress(UpdateProgress{Phase: "downloading", BytesDone: 0, BytesTotal: total, Message: "Downloading " + assetName + "…"})

	for {
		if err := ctx.Err(); err != nil {
			return cleanupFile(err)
		}
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			written += int64(n)
			if written > maxUpdateAssetBytes {
				return cleanupFile(fmt.Errorf("update download exceeded %d MiB limit", maxUpdateAssetBytes>>20))
			}
			chunk := buf[:n]
			if _, werr := out.Write(chunk); werr != nil {
				return cleanupFile(werr)
			}
			_, _ = hasher.Write(chunk)
			if time.Since(lastReport) >= 100*time.Millisecond {
				emitProgress(UpdateProgress{Phase: "downloading", BytesDone: written, BytesTotal: total, Message: "Downloading " + assetName + "…"})
				lastReport = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return cleanupFile(fmt.Errorf("download update: %w", audible.RedactURLError(readErr)))
		}
	}
	if err := out.Sync(); err != nil {
		return cleanupFile(err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dstPath)
		return err
	}

	emitProgress(UpdateProgress{Phase: "verifying", BytesDone: written, BytesTotal: written, Message: "Verifying SHA-256 checksum…"})
	gotHash := strings.ToLower(hex.EncodeToString(hasher.Sum(nil)))
	if subtle.ConstantTimeCompare([]byte(gotHash), []byte(wantHash)) != 1 {
		_ = os.Remove(dstPath)
		return fmt.Errorf("SHA-256 checksum mismatch for %s (got %s, want %s)", assetName, gotHash, wantHash)
	}
	return nil
}

func extractZipSafe(zipPath, dstDir string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("open zip: %w", err)
	}
	defer zr.Close()

	dstRoot := filepath.Clean(dstDir)
	var totalExtracted uint64

	for _, f := range zr.File {
		name := filepath.ToSlash(strings.TrimSpace(f.Name))
		if name == "" || strings.HasPrefix(name, "/") {
			return fmt.Errorf("zip entry %q has unsafe path", f.Name)
		}
		cleanRel := filepath.Clean(filepath.FromSlash(f.Name))
		if filepath.IsAbs(cleanRel) || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("zip entry %q escapes target directory", f.Name)
		}
		if filepath.VolumeName(cleanRel) != "" {
			return fmt.Errorf("zip entry %q contains volume prefix", f.Name)
		}
		if cleanRel == "." {
			continue
		}
		target := filepath.Join(dstRoot, cleanRel)

		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}

		mode := f.Mode()
		if mode&os.ModeSymlink != 0 {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			linkBytes, lerr := io.ReadAll(io.LimitReader(rc, 4096+1))
			_ = rc.Close()
			if lerr != nil {
				return lerr
			}
			if len(linkBytes) > 4096 {
				return fmt.Errorf("zip symlink %q target too long", f.Name)
			}
			linkTarget := string(linkBytes)
			if filepath.IsAbs(linkTarget) {
				return fmt.Errorf("zip symlink %q has absolute target", f.Name)
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(target), linkTarget))
			relCheck, relErr := filepath.Rel(dstRoot, resolved)
			if relErr != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
				return fmt.Errorf("zip symlink %q escapes extraction root", f.Name)
			}
			_ = os.Remove(target)
			if err := os.Symlink(linkTarget, target); err != nil {
				return err
			}
			continue
		}

		if f.UncompressedSize64 > maxZipExtractBytes || totalExtracted+f.UncompressedSize64 > maxZipExtractBytes {
			return fmt.Errorf("zip contents exceed %d MiB safety limit", maxZipExtractBytes>>20)
		}

		perm := mode.Perm()
		if perm == 0 {
			perm = 0o644
		}
		perm |= 0o600 // keep owner read/write so staged cleanup always works

		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
		if err != nil {
			_ = rc.Close()
			return err
		}
		remaining := int64(maxZipExtractBytes - totalExtracted)
		n, copyErr := io.Copy(out, io.LimitReader(rc, remaining+1))
		closeOutErr := out.Close()
		closeInErr := rc.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeOutErr != nil {
			return closeOutErr
		}
		if closeInErr != nil {
			return closeInErr
		}
		if n > remaining {
			return fmt.Errorf("zip contents exceed %d MiB safety limit", maxZipExtractBytes>>20)
		}
		totalExtracted += uint64(n)
	}
	return nil
}

func applyUpdateAsset(target installTarget, downloadedPath, stageDir string) error {
	switch target.kind {
	case installMacApp:
		extractDir := filepath.Join(stageDir, "extract")
		if err := os.MkdirAll(extractDir, 0o755); err != nil {
			return err
		}
		if err := extractZipSafe(downloadedPath, extractDir); err != nil {
			return err
		}
		entries, err := os.ReadDir(extractDir)
		if err != nil {
			return err
		}
		var newApp string
		for _, e := range entries {
			if e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".app") {
				if newApp != "" {
					return fmt.Errorf("update archive contains multiple .app bundles")
				}
				newApp = filepath.Join(extractDir, e.Name())
			}
		}
		if newApp == "" {
			return fmt.Errorf("update archive does not contain an .app bundle")
		}
		if _, err := os.Stat(filepath.Join(newApp, "Contents", "Info.plist")); err != nil {
			return fmt.Errorf("invalid .app bundle: missing Contents/Info.plist")
		}
		exePath := filepath.Join(newApp, "Contents", "MacOS", "audiliberate")
		exeInfo, err := os.Stat(exePath)
		if err != nil || !exeInfo.Mode().IsRegular() {
			return fmt.Errorf("invalid .app bundle: missing executable")
		}
		if err := os.Chmod(exePath, 0o755); err != nil {
			return err
		}

		backupApp := filepath.Join(stageDir, "backup.app")
		if err := os.Rename(target.path, backupApp); err != nil {
			return fmt.Errorf("back up current app bundle: %w", err)
		}
		if err := os.Rename(newApp, target.path); err != nil {
			_ = os.Rename(backupApp, target.path)
			return fmt.Errorf("install updated app bundle: %w", err)
		}
		return nil

	case installLinuxAppImage:
		if err := verifyFileHeader(downloadedPath, func(hdr []byte) error {
			// ELF header (0x7f ELF) + AppImage type-2 magic ("AI\x02") at offset 8..10.
			if len(hdr) < 11 || hdr[0] != 0x7f || hdr[1] != 'E' || hdr[2] != 'L' || hdr[3] != 'F' || hdr[8] != 'A' || hdr[9] != 'I' || hdr[10] != 0x02 {
				return fmt.Errorf("downloaded file is not a valid AppImage")
			}
			return nil
		}); err != nil {
			return err
		}
		if err := os.Chmod(downloadedPath, 0o755); err != nil {
			return err
		}
		if err := os.Rename(downloadedPath, target.path); err != nil {
			return fmt.Errorf("replace AppImage: %w", err)
		}
		return nil

	case installWindowsExe:
		extractDir := filepath.Join(stageDir, "extract")
		if err := os.MkdirAll(extractDir, 0o755); err != nil {
			return err
		}
		if err := extractZipSafe(downloadedPath, extractDir); err != nil {
			return err
		}
		newExe, err := findRegularFile(extractDir, "audiliberate.exe")
		if err != nil {
			return fmt.Errorf("update archive missing audiliberate.exe: %w", err)
		}
		if err := verifyFileHeader(newExe, func(hdr []byte) error {
			if len(hdr) < 2 || hdr[0] != 'M' || hdr[1] != 'Z' {
				return fmt.Errorf("downloaded executable is not a valid Windows binary")
			}
			return nil
		}); err != nil {
			return err
		}
		oldExe := target.path + ".old"
		_ = os.Remove(oldExe)
		if err := os.Rename(target.path, oldExe); err != nil {
			return fmt.Errorf("move running executable aside: %w", err)
		}
		if err := os.Rename(newExe, target.path); err != nil {
			_ = os.Rename(oldExe, target.path)
			return fmt.Errorf("install updated executable: %w", err)
		}
		return nil

	default:
		return fmt.Errorf("unsupported install target")
	}
}

func verifyFileHeader(path string, check func(hdr []byte) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var buf [16]byte
	n, err := io.ReadFull(f, buf[:])
	if err != nil && err != io.ErrUnexpectedEOF {
		return err
	}
	return check(buf[:n])
}

func findRegularFile(root, wantName string) (string, error) {
	var found string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.EqualFold(d.Name(), wantName) {
			found = p
			return io.EOF
		}
		return nil
	})
	if err != nil && err != io.EOF {
		return "", err
	}
	if found == "" {
		return "", fmt.Errorf("%s not found", wantName)
	}
	return found, nil
}

func isDevVersion(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, "dev") {
		return true
	}
	lower := strings.ToLower(s)
	return strings.HasSuffix(lower, "-dev") || strings.HasSuffix(lower, "-dirty")
}

func normalizeTagVersion(tag string) string {
	t := strings.TrimSpace(tag)
	if t == "" {
		return ""
	}
	if strings.HasPrefix(t, "v") || strings.HasPrefix(t, "V") {
		return "v" + t[1:]
	}
	return "v" + t
}

func parseSemver(raw string) (major, minor, patch int, prerelease string, ok bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if s == "" {
		return 0, 0, 0, "", false
	}
	if core, _, hasBuild := strings.Cut(s, "+"); hasBuild {
		s = core
	}
	if core, pre, hasPre := strings.Cut(s, "-"); hasPre {
		s = core
		prerelease = pre
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, 0, 0, "", false
	}
	parseNonNeg := func(p string) (int, bool) {
		if p == "" || strings.ContainsAny(p, "+- \t") {
			return 0, false
		}
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 {
			return 0, false
		}
		return v, true
	}
	var valid bool
	major, valid = parseNonNeg(parts[0])
	if !valid {
		return 0, 0, 0, "", false
	}
	minor, valid = parseNonNeg(parts[1])
	if !valid {
		return 0, 0, 0, "", false
	}
	if len(parts) == 3 {
		patch, valid = parseNonNeg(parts[2])
		if !valid {
			return 0, 0, 0, "", false
		}
	}
	return major, minor, patch, prerelease, true
}

func isNewerVersion(current, latest string) bool {
	if isDevVersion(current) {
		return false
	}
	cMaj, cMin, cPat, cPre, cOK := parseSemver(current)
	lMaj, lMin, lPat, lPre, lOK := parseSemver(latest)
	if !cOK || !lOK {
		return false
	}
	if lMaj != cMaj {
		return lMaj > cMaj
	}
	if lMin != cMin {
		return lMin > cMin
	}
	if lPat != cPat {
		return lPat > cPat
	}
	return cPre != "" && lPre == ""
}
