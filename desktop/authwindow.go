package main

import (
	"errors"
	"net/url"
	"strings"

	"audiliberate/internal/audible"
)

var (
	errAuthWindowCancelled   = errors.New("sign-in cancelled")
	errAuthWindowUnsupported = errors.New("in-app sign-in window is not available on this platform")
)

type authWindowConfig struct {
	URL               string
	Title             string
	MarketplaceDomain string
}

// isAllowedAuthMainURL reports whether rawURL is safe to load as the top-level
// document in the isolated auth webview (HTTPS on a trusted Amazon/Audible host,
// or about:blank during initialization).
func isAllowedAuthMainURL(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return false
	}
	if strings.EqualFold(trimmed, "about:blank") {
		return true
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Scheme, "https") && audible.IsTrustedAudibleHost(u.Hostname())
}

// isAllowedAuthSubframeURL reports whether rawURL may be loaded in an embedded
// subframe (such as Amazon CAPTCHA / AWS WAF challenges) while blocking local,
// HTTP, JavaScript, and internal Wails schemes.
func isAllowedAuthSubframeURL(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return false
	}
	if strings.EqualFold(trimmed, "about:blank") || strings.EqualFold(trimmed, "about:srcdoc") {
		return true
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "data", "blob":
		return true
	default:
		return false
	}
}

// extractAuthCallbackURL checks if rawURL is the final OAuth/MAP landing URL
// carrying an authorization code on a trusted Amazon/Audible HTTPS host.
func extractAuthCallbackURL(rawURL string) (string, bool) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", false
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || !audible.IsTrustedAudibleHost(u.Hostname()) {
		return "", false
	}
	if !strings.Contains(strings.ToLower(u.Path), "maplanding") {
		return "", false
	}
	code, err := audible.AuthorizationCode(trimmed)
	if err != nil || code == "" {
		return "", false
	}
	return trimmed, true
}

// formatAuthOrigin returns a scheme + lowercase hostname label suitable for the
// native read-only origin bar, stripping any path, query string, or tokens.
func formatAuthOrigin(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || strings.EqualFold(trimmed, "about:blank") {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" {
		return ""
	}
	return "https://" + strings.ToLower(u.Hostname())
}
