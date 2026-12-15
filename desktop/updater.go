package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"audiliberate/internal/audible"
)

const (
	latestReleaseAPIURL     = "https://api.github.com/repos/crueber/audiliberate/releases/latest"
	releasesPageURL         = "https://github.com/crueber/audiliberate/releases/latest"
	updateCheckTimeout      = 8 * time.Second
	maxReleaseResponseBytes = 512 * 1024
)

// UpdateInfo describes the result of checking GitHub Releases against the running build.
type UpdateInfo struct {
	CurrentVersion string `json:"currentVersion"`
	LatestVersion  string `json:"latestVersion,omitempty"`
	ReleaseURL     string `json:"releaseUrl,omitempty"`
	Available      bool   `json:"available"`
	IsDevBuild     bool   `json:"isDevBuild,omitempty"`
	Checked        bool   `json:"checked"`
	Error          string `json:"error,omitempty"`
}

type githubReleasePayload struct {
	TagName    string `json:"tag_name"`
	HTMLURL    string `json:"html_url"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
}

func checkForLatestRelease(ctx context.Context, currentVersion string) UpdateInfo {
	return fetchLatestRelease(ctx, nil, latestReleaseAPIURL, currentVersion)
}

func fetchLatestRelease(ctx context.Context, client *http.Client, endpoint, currentVersion string) UpdateInfo {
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
	return info
}

func isTrustedUpdateAPIHost(host string) bool {
	return strings.EqualFold(host, "api.github.com") || strings.EqualFold(host, "github.com")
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
