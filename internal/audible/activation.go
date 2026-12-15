package audible

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// FetchActivationBytes refreshes the activation blob using the website cookies
// and returns the 8-char activation hex string.
func FetchActivationBytes(ctx context.Context, af *AuthFile, domain string) (string, error) {
	if domain == "" {
		domain = "com"
	} else if vd, ok := validDomain(domain); ok {
		domain = vd
	} else {
		return "", fmt.Errorf("audible: untrusted domain %q", domain)
	}
	token, err := playerToken(ctx, af, domain)
	if err != nil {
		return "", err
	}
	blob, err := activationBlob(ctx, token, domain)
	if err != nil {
		return "", err
	}
	return extractActivationBytes(blob)
}

func playerToken(ctx context.Context, af *AuthFile, domain string) (string, error) {
	sum := sha1.Sum(nil)
	playerID := base64.StdEncoding.EncodeToString(sum[:])
	q := url.Values{}
	q.Set("ipRedirectOverride", "true")
	q.Set("playerType", "software")
	q.Set("bp_ua", "y")
	q.Set("playerModel", "Desktop")
	q.Set("playerId", playerID)
	q.Set("playerManufacturer", "Audible")
	q.Set("serial", "")
	u := "https://www.audible." + domain + "/player-auth-token?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	if cookie := cookieHeader(af); cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	client := &http.Client{
		Timeout: 60 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("audible: too many redirects")
			}
			if !strings.EqualFold(req.URL.Scheme, "https") || !IsTrustedAudibleHost(req.URL.Hostname()) {
				return fmt.Errorf("audible: refusing redirect to untrusted host %q", req.URL.Hostname())
			}
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", RedactURLError(err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	parsed := resp.Request.URL.Query()
	token := parsed.Get("playerToken")
	if token == "" {
		return "", fmt.Errorf("audible: no playerToken in redirect URL")
	}
	return token, nil
}

func activationBlob(ctx context.Context, token, domain string) ([]byte, error) {
	if domain == "" {
		domain = "com"
	}
	base := "https://www.audible." + domain + "/license/licenseForCustomerToken"
	client := &http.Client{Timeout: 60 * time.Second}
	get := func(params url.Values) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"?"+params.Encode(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "Audible Download Manager")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		raw, err := readAllLimited(resp.Body)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("audible: activation HTTP %d", resp.StatusCode)
		}
		return raw, nil
	}
	dereg := url.Values{"customer_token": {token}, "action": {"de-register"}}
	reg := url.Values{"customer_token": {token}}
	if _, err := get(dereg); err != nil {
		return nil, err
	}
	raw, err := get(reg)
	_, _ = get(dereg)
	return raw, err
}

func extractActivationBytes(data []byte) (string, error) {
	if len(data) < 0x238 {
		return "", fmt.Errorf("audible: activation blob too short (%d)", len(data))
	}
	data = data[len(data)-0x238:]
	var out []byte
	for i := 0; i < 8; i++ {
		off := i * 71
		if off+70 > len(data) {
			return "", fmt.Errorf("audible: activation blob truncated")
		}
		out = append(out, data[off:off+70]...)
	}
	if len(out) < 4 {
		return "", fmt.Errorf("audible: activation data truncated")
	}
	v := binary.LittleEndian.Uint32(out[:4])
	s := fmt.Sprintf("%x", v)
	if len(s) < 8 {
		s = strings.Repeat("0", 8-len(s)) + s
	}
	return s, nil
}

func cookieHeader(af *AuthFile) string {
	var parts []string
	for k, v := range af.WebsiteCookies {
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, "; ")
}
