package audible

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Marketplace describes an Audible storefront.
type Marketplace struct {
	CountryCode   string
	Domain        string
	MarketPlaceID string
}

var Marketplaces = map[string]Marketplace{
	"us": {CountryCode: "us", Domain: "com", MarketPlaceID: "AF2M0KC94RCEA"},
	"ca": {CountryCode: "ca", Domain: "ca", MarketPlaceID: "A2CQZ5RBY40XE"},
	"uk": {CountryCode: "uk", Domain: "co.uk", MarketPlaceID: "A2I9A3Q2GNFNGQ"},
	"de": {CountryCode: "de", Domain: "de", MarketPlaceID: "AN7V1F1VY261K"},
	"fr": {CountryCode: "fr", Domain: "fr", MarketPlaceID: "A2728XDNODOQ8T"},
	"it": {CountryCode: "it", Domain: "it", MarketPlaceID: "A2N7FU2W2BU2ZC"},
	"au": {CountryCode: "au", Domain: "com.au", MarketPlaceID: "AN7EY7DTAW63G"},
	"in": {CountryCode: "in", Domain: "in", MarketPlaceID: "AJO3FBRUE6J4S"},
	"jp": {CountryCode: "jp", Domain: "co.jp", MarketPlaceID: "A1QAP3MOU4173J"},
	"es": {CountryCode: "es", Domain: "es", MarketPlaceID: "ALMIKO4SZCSAR"},
	"br": {CountryCode: "br", Domain: "com.br", MarketPlaceID: "A10J1VAYUDTYRN"},
}

// LoginSession holds the PKCE/device state between "open the browser" and
// "paste the redirect URL".
type LoginSession struct {
	Marketplace  string `json:"marketplace"`
	Serial       string `json:"serial"`
	CodeVerifier string `json:"code_verifier"`
	URL          string `json:"url"`
	WithUsername bool   `json:"with_username"`
}

// NewLoginSession builds an Amazon sign-in URL for a new Audible device.
func NewLoginSession(marketplace string, withUsername bool) (*LoginSession, error) {
	mp, ok := Marketplaces[strings.ToLower(marketplace)]
	if !ok {
		return nil, fmt.Errorf("audible: unknown marketplace %q", marketplace)
	}
	verifier, err := randomURLSafe(32)
	if err != nil {
		return nil, err
	}
	serial, err := randomAlnum(40)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	clientID := hex.EncodeToString([]byte(serial + "#" + DeviceType))

	base := "https://www.amazon." + mp.Domain + "/ap/signin"
	ret := "https://www.amazon." + mp.Domain + "/ap/maplanding"
	assoc := "amzn_audible_ios_" + mp.CountryCode
	page := "amzn_audible_ios"
	if withUsername {
		if mp.Domain != "de" && mp.Domain != "com" && mp.Domain != "co.uk" {
			return nil, fmt.Errorf("audible: username login only supports de/com/co.uk")
		}
		base = "https://www.audible." + mp.Domain + "/ap/signin"
		ret = "https://www.audible." + mp.Domain + "/ap/maplanding"
		assoc = "amzn_audible_ios_lap_" + mp.CountryCode
		page = "amzn_audible_ios_privatepool"
	}

	q := url.Values{}
	q.Set("openid.oa2.response_type", "code")
	q.Set("openid.oa2.code_challenge_method", "S256")
	q.Set("openid.oa2.code_challenge", challenge)
	q.Set("openid.return_to", ret)
	q.Set("openid.assoc_handle", assoc)
	q.Set("openid.identity", "http://specs.openid.net/auth/2.0/identifier_select")
	q.Set("pageId", page)
	q.Set("accountStatusPolicy", "P1")
	q.Set("openid.claimed_id", "http://specs.openid.net/auth/2.0/identifier_select")
	q.Set("openid.mode", "checkid_setup")
	q.Set("openid.ns.oa2", "http://www.amazon.com/ap/ext/oauth/2")
	q.Set("openid.oa2.client_id", "device:"+clientID)
	q.Set("openid.ns.pape", "http://specs.openid.net/extensions/pape/1.0")
	q.Set("marketPlaceId", mp.MarketPlaceID)
	q.Set("openid.oa2.scope", "device_auth_access")
	q.Set("forceMobileLayout", "true")
	q.Set("openid.ns", "http://specs.openid.net/auth/2.0")
	q.Set("openid.pape.max_auth_age", "0")

	return &LoginSession{
		Marketplace:  strings.ToLower(marketplace),
		Serial:       serial,
		CodeVerifier: verifier,
		URL:          base + "?" + q.Encode(),
		WithUsername: withUsername,
	}, nil
}

// AuthorizationCode extracts the code from the final maplanding URL.
func AuthorizationCode(responseURL string) (string, error) {
	u, err := url.Parse(responseURL)
	if err != nil {
		return "", err
	}
	if code := u.Query().Get("openid.oa2.authorization_code"); code != "" {
		return code, nil
	}
	// Some flows return it in the fragment.
	if u.Fragment != "" {
		if v, err := url.ParseQuery(u.Fragment); err == nil {
			if code := v.Get("openid.oa2.authorization_code"); code != "" {
				return code, nil
			}
		}
	}
	return "", fmt.Errorf("audible: no authorization code in response URL")
}

type registerResponse struct {
	Response struct {
		Success struct {
			Tokens struct {
				MacDMS struct {
					ADPToken         string `json:"adp_token"`
					DevicePrivateKey string `json:"device_private_key"`
				} `json:"mac_dms"`
				Bearer struct {
					AccessToken  string  `json:"access_token"`
					RefreshToken string  `json:"refresh_token"`
					ExpiresIn    flexInt `json:"expires_in"`
				} `json:"bearer"`
				WebsiteCookies []struct {
					Name  string `json:"Name"`
					Value string `json:"Value"`
				} `json:"website_cookies"`
				StoreAuthenticationCookie json.RawMessage `json:"store_authentication_cookie"`
			} `json:"tokens"`
			Extensions struct {
				DeviceInfo   json.RawMessage `json:"device_info"`
				CustomerInfo json.RawMessage `json:"customer_info"`
			} `json:"extensions"`
		} `json:"success"`
	} `json:"response"`
}

// Register exchanges an authorization code for a new Audible device and
// returns the auth file contents.
func Register(ctx context.Context, s *LoginSession, authorizationCode string) (*AuthFile, error) {
	mp := Marketplaces[s.Marketplace]
	clientID := hex.EncodeToString([]byte(s.Serial + "#" + DeviceType))
	target := "amazon"
	if s.WithUsername {
		target = "audible"
	}
	body := map[string]any{
		"requested_token_type": []string{"bearer", "mac_dms", "website_cookies", "store_authentication_cookie"},
		"cookies":              map[string]any{"website_cookies": []any{}, "domain": ".amazon." + mp.Domain},
		"registration_data": map[string]any{
			"domain":           "Device",
			"app_version":      AppVersion,
			"device_serial":    s.Serial,
			"device_type":      DeviceType,
			"device_name":      "%FIRST_NAME%%FIRST_NAME_POSSESSIVE_STRING%%DUPE_STRATEGY_1ST%Audible for iPhone",
			"os_version":       OSVersion,
			"software_version": SoftwareVersion,
			"device_model":     DeviceModel,
			"app_name":         AppName,
		},
		"auth_data": map[string]any{
			"client_id":          clientID,
			"authorization_code": authorizationCode,
			"code_verifier":      s.CodeVerifier,
			"code_algorithm":     "SHA-256",
			"client_domain":      "DeviceLegacy",
		},
		"requested_extensions": []string{"device_info", "customer_info"},
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	endpoint := "https://api." + target + "." + mp.Domain + "/auth/register"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(raw)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Audible/"+AppVersion+" (iPhone; iOS "+OSVersion+")")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	respRaw, err := readAllLimited(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("audible: register HTTP %d: %s", resp.StatusCode, snippet(respRaw))
	}
	var rr registerResponse
	if err := json.Unmarshal(respRaw, &rr); err != nil {
		return nil, fmt.Errorf("audible: register JSON: %w", err)
	}
	succ := rr.Response.Success
	af := &AuthFile{
		ADPToken:         succ.Tokens.MacDMS.ADPToken,
		DevicePrivateKey: succ.Tokens.MacDMS.DevicePrivateKey,
		AccessToken:      succ.Tokens.Bearer.AccessToken,
		RefreshToken:     succ.Tokens.Bearer.RefreshToken,
		Expires:          float64(time.Now().Add(time.Duration(int(succ.Tokens.Bearer.ExpiresIn)) * time.Second).Unix()),
		LocaleCode:       mp.CountryCode,
		WithUsername:     s.WithUsername,
	}
	for _, c := range succ.Tokens.WebsiteCookies {
		if af.WebsiteCookies == nil {
			af.WebsiteCookies = map[string]string{}
		}
		af.WebsiteCookies[c.Name] = strings.ReplaceAll(c.Value, `"`, "")
	}
	if len(succ.Tokens.StoreAuthenticationCookie) > 0 {
		var obj struct {
			Cookie string `json:"cookie"`
		}
		if json.Unmarshal(succ.Tokens.StoreAuthenticationCookie, &obj) == nil && obj.Cookie != "" {
			af.StoreAuthenticationCookie.Cookie = obj.Cookie
		} else {
			var s string
			if json.Unmarshal(succ.Tokens.StoreAuthenticationCookie, &s) == nil {
				af.StoreAuthenticationCookie.Cookie = s
			}
		}
	}
	if len(succ.Extensions.DeviceInfo) > 0 {
		_ = json.Unmarshal(succ.Extensions.DeviceInfo, &af.DeviceInfo)
	}
	if len(succ.Extensions.CustomerInfo) > 0 {
		_ = json.Unmarshal(succ.Extensions.CustomerInfo, &af.CustomerInfo)
	}
	return af, nil
}

// flexInt accepts either a JSON number or a quoted numeric string. Audible
// returns expires_in as a string in some responses.
type flexInt int

func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return err
	}
	*f = flexInt(n)
	return nil
}

func randomURLSafe(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func randomAlnum(n int) (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b), nil
}
