// Package audible is our own Audible API client: auth file import, request
// signing, library pagination, content licensing, and downloads. It does not
// depend on audible-cli, Python, or any Audible SDK.
package audible

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AuthFile mirrors the subset of audible-cli's audible.json that we need.
type AuthFile struct {
	WebsiteCookies map[string]string `json:"website_cookies"`
	ADPToken       string            `json:"adp_token"`
	AccessToken    string            `json:"access_token"`
	RefreshToken   string            `json:"refresh_token"`

	DevicePrivateKey string `json:"device_private_key"`

	StoreAuthenticationCookie struct {
		Cookie string `json:"cookie"`
	} `json:"store_authentication_cookie"`

	DeviceInfo struct {
		DeviceName         string `json:"device_name"`
		DeviceSerialNumber string `json:"device_serial_number"`
		DeviceType         string `json:"device_type"`
	} `json:"device_info"`

	CustomerInfo struct {
		AccountPool string `json:"account_pool"`
		UserID      string `json:"user_id"`
		HomeRegion  string `json:"home_region"`
		Name        string `json:"name"`
		GivenName   string `json:"given_name"`
	} `json:"customer_info"`

	Expires         float64 `json:"expires"`
	LocaleCode      string  `json:"locale_code"`
	WithUsername    bool    `json:"with_username"`
	ActivationBytes string  `json:"activation_bytes"`
}

// Auth is a loaded auth file plus a parsed RSA key.
type Auth struct {
	File     AuthFile
	key      *rsa.PrivateKey
	mu       sync.Mutex
	path     string
	Domain   string // e.g. "com"
	BaseURL  string // e.g. "https://api.audible.com/1.0"
	OnChange func(AuthFile)
}

// LoadAuth reads an audible-cli auth file.
func LoadAuth(path, domain string) (*Auth, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var af AuthFile
	if err := json.Unmarshal(raw, &af); err != nil {
		return nil, fmt.Errorf("audible: bad auth file: %w", err)
	}
	return AuthFromFile(af, domain)
}

// AuthFromFile builds an Auth from an in-memory auth record.
func AuthFromFile(af AuthFile, domain string) (*Auth, error) {
	if af.DeviceInfo.DeviceSerialNumber == "" && af.RefreshToken == "" {
		return nil, fmt.Errorf("audible: auth record has no device serial or refresh token")
	}
	a := &Auth{File: af}
	if domain != "" {
		vd, ok := validDomain(domain)
		if !ok {
			return nil, fmt.Errorf("audible: untrusted domain %q", domain)
		}
		a.Domain = vd
	} else if af.LocaleCode != "" {
		vd, ok := domainForLocale(af.LocaleCode)
		if !ok {
			return nil, fmt.Errorf("audible: unknown locale_code %q", af.LocaleCode)
		}
		a.Domain = vd
	} else {
		a.Domain = "com"
	}
	a.BaseURL = "https://api.audible." + a.Domain + "/1.0"
	if af.DevicePrivateKey != "" {
		key, err := parsePrivateKey(af.DevicePrivateKey)
		if err != nil {
			return nil, fmt.Errorf("audible: device private key: %w", err)
		}
		a.key = key
	}
	return a, nil
}

// SetDomain switches the marketplace domain (com, co.uk, de, ...).
func (a *Auth) SetDomain(d string) {
	vd, ok := validDomain(d)
	if !ok {
		return
	}
	a.Domain = vd
	a.BaseURL = "https://api.audible." + vd + "/1.0"
}

func validDomain(d string) (string, bool) {
	d = strings.ToLower(strings.TrimSpace(d))
	if d == "" {
		return "", false
	}
	for _, mp := range Marketplaces {
		if mp.Domain == d {
			return d, true
		}
	}
	return "", false
}

func domainForLocale(code string) (string, bool) {
	code = strings.ToLower(strings.TrimSpace(code))
	if code == "" {
		return "com", true
	}
	if mp, ok := Marketplaces[code]; ok {
		return mp.Domain, true
	}
	if code == "gb" {
		return "co.uk", true
	}
	return "", false
}

func parsePrivateKey(s string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(s))
	if block == nil {
		return nil, fmt.Errorf("no PEM block")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("not an RSA key")
	}
	return rk, nil
}

// Valid reports whether a usable auth mode exists.
func (a *Auth) Valid() bool {
	return a.key != nil || a.File.AccessToken != "" || a.File.RefreshToken != ""
}

// Refresh fetches a new access token using the refresh token.
func (a *Auth) Refresh(ctx context.Context) error {
	if a.File.RefreshToken == "" {
		return fmt.Errorf("audible: no refresh token")
	}
	target := "amazon"
	if a.File.WithUsername {
		target = "audible"
	}
	u := "https://api." + target + "." + a.Domain + "/auth/token"
	form := map[string]string{
		"app_name":             AppName,
		"app_version":          AppVersion,
		"source_token":         a.File.RefreshToken,
		"requested_token_type": "access_token",
		"source_token_type":    "refresh_token",
	}
	body, status, err := postForm(ctx, u, form)
	if err != nil {
		return err
	}
	if status != 200 {
		return fmt.Errorf("audible: token refresh HTTP %d: %s", status, snippet(body))
	}
	var out struct {
		AccessToken string  `json:"access_token"`
		ExpiresIn   flexInt `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return fmt.Errorf("audible: token refresh: %w", err)
	}
	a.mu.Lock()
	a.File.AccessToken = out.AccessToken
	a.File.Expires = float64(time.Now().Add(time.Duration(out.ExpiresIn) * time.Second).Unix())
	notify := a.OnChange
	af := a.File
	a.mu.Unlock()
	if notify != nil {
		notify(af)
	}
	return nil
}

// Notify persists the current auth record through OnChange.
func (a *Auth) Notify() {
	a.mu.Lock()
	notify := a.OnChange
	af := a.File
	a.mu.Unlock()
	if notify != nil {
		notify(af)
	}
}

// SetActivationBytes updates and persists activation bytes.
func (a *Auth) SetActivationBytes(s string) {
	a.mu.Lock()
	a.File.ActivationBytes = s
	notify := a.OnChange
	af := a.File
	a.mu.Unlock()
	if notify != nil {
		notify(af)
	}
}

// AccessTokenValid reports whether the bearer token is still valid.
func (a *Auth) AccessTokenValid() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.File.AccessToken != "" && time.Now().Unix() < int64(a.File.Expires)
}

// AccessToken returns the current bearer token safely.
func (a *Auth) AccessToken() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.File.AccessToken
}

// Sign returns the x-adp-* headers for a request.
func (a *Auth) Sign(method, path string, body []byte) map[string]string {
	if a.key == nil || a.File.ADPToken == "" {
		return nil
	}
	date := time.Now().UTC().Format("2006-01-02T15:04:05.000000+00:00") + "Z"
	data := method + "\n" + path + "\n" + date + "\n" + string(body) + "\n" + a.File.ADPToken
	digest := sha256.Sum256([]byte(data))
	sig, err := rsa.SignPKCS1v15(rand.Reader, a.key, crypto.SHA256, digest[:])
	if err != nil {
		return nil
	}
	return map[string]string{
		"x-adp-token":     a.File.ADPToken,
		"x-adp-alg":       "SHA256withRSA:1.0",
		"x-adp-signature": base64.StdEncoding.EncodeToString(sig) + ":" + date,
	}
}

// ActivationBytes returns the 4-byte activation value.
func (a *Auth) ActivationBytes() ([]byte, error) {
	s := strings.TrimSpace(a.File.ActivationBytes)
	if s == "" {
		return nil, fmt.Errorf("audible: auth file has no activation_bytes")
	}
	if len(s) != 8 {
		return nil, fmt.Errorf("audible: activation_bytes must be 8 hex chars, got %d", len(s))
	}
	if _, err := strconv.ParseUint(s, 16, 32); err != nil {
		return nil, fmt.Errorf("audible: bad activation_bytes: %w", err)
	}
	out := make([]byte, 4)
	for i := 0; i < 4; i++ {
		v, _ := strconv.ParseUint(s[i*2:i*2+2], 16, 8)
		out[i] = byte(v)
	}
	return out, nil
}

func snippet(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 500 {
		s = s[:500] + "…"
	}
	return s
}
