package audible

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"audiliberate/internal/aax"
)

// ErrNotAAX means the item has no legacy AAX codec.
type ErrNotAAX struct{ Title string }

func (e ErrNotAAX) Error() string {
	return fmt.Sprintf("audible: %q is not downloadable as AAX", e.Title)
}

// PickAAXCodec returns the best legacy AAX codec name and enhanced codec.
// Codec names look like "aax_22_64" / "aax_44_128".
func PickAAXCodec(item LibraryItem) (name, enhanced string, ok bool) {
	bestRate, bestBits := -1, -1
	for _, c := range item.AvailableCodecs {
		n := strings.ToLower(c.Name)
		if !strings.HasPrefix(n, "aax_") {
			continue
		}
		parts := strings.Split(strings.TrimPrefix(n, "aax_"), "_")
		if len(parts) != 2 {
			continue
		}
		rate, err1 := strconv.Atoi(parts[0])
		bits, err2 := strconv.Atoi(parts[1])
		if err1 != nil || err2 != nil {
			continue
		}
		if rate > bestRate || (rate == bestRate && bits > bestBits) {
			bestRate, bestBits = rate, bits
			name = strings.ToUpper(c.Name)
			enhanced = c.EnhancedCodec
			ok = true
		}
	}
	return
}

// AAXLocation asks Audible for the CDN URL of an AAX download.
func (c *Client) AAXLocation(ctx context.Context, asin, enhancedCodec string) (string, error) {
	u := "https://cde-ta-g7g.amazon.com/FionaCDEServiceEngine/FSDownloadContent"
	q := url.Values{}
	q.Set("type", "AUDI")
	q.Set("currentTransportMethod", "WIFI")
	q.Set("key", asin)
	q.Set("codec", enhancedCodec)
	full := u + "?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodHead, full, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", c.UA)
	if sig := c.Auth.Sign(http.MethodHead, req.URL.RequestURI(), nil); sig != nil {
		for k, v := range sig {
			req.Header.Set(k, v)
		}
	}
	client := &http.Client{
		Timeout: 60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return "", fmt.Errorf("audible: AAX URL HTTP %d", resp.StatusCode)
	}
	loc := resp.Header.Get("Location")
	if loc == "" {
		return "", fmt.Errorf("audible: AAX URL response had no Location")
	}
	loc = strings.Replace(loc, "cds.audible.com", "cds.audible."+c.Auth.Domain, 1)
	return loc, nil
}

// DownloadFile streams rawURL into dest, resuming a .part file when possible.
func (c *Client) DownloadFile(ctx context.Context, rawURL, dest string) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return 0, err
	}
	part := dest + ".part"
	var start int64
	if st, err := os.Stat(part); err == nil {
		start = st.Size()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", c.UA)
	if start > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(start, 10)+"-")
	}
	if sig := c.Auth.Sign(http.MethodGet, req.URL.RequestURI(), nil); sig != nil {
		for k, v := range sig {
			req.Header.Set(k, v)
		}
	}

	client := &http.Client{Timeout: 0} // streaming; transport keeps its own timeouts
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	flags := os.O_CREATE | os.O_WRONLY
	switch {
	case start > 0 && resp.StatusCode == http.StatusPartialContent:
		flags |= os.O_APPEND
	case resp.StatusCode == http.StatusOK:
		start = 0
		flags |= os.O_TRUNC
	default:
		return 0, fmt.Errorf("audible: download HTTP %d", resp.StatusCode)
	}

	f, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(f, resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return start + n, err
	}
	if err := os.Rename(part, dest); err != nil {
		return start + n, err
	}
	return start + n, nil
}

// AAXCLicense is the result of a successful license request.
type AAXCLicense struct {
	URL     string
	Codec   string
	Voucher *aax.Voucher
	Key     []byte
	IV      []byte
}

type licenseResponse struct {
	ContentLicense struct {
		StatusCode      string `json:"status_code"`
		Message         string `json:"message"`
		ASIN            string `json:"asin"`
		LicenseResponse string `json:"license_response"`
		ContentMetadata struct {
			ContentURL struct {
				OfflineURL string `json:"offline_url"`
			} `json:"content_url"`
			ContentReference struct {
				ContentFormat string `json:"content_format"`
			} `json:"content_reference"`
		} `json:"content_metadata"`
		LicenseDenialReasons []struct {
			Message         string `json:"message"`
			RejectionReason string `json:"rejectionReason"`
			ValidationType  string `json:"validationType"`
		} `json:"license_denial_reasons"`
	} `json:"content_license"`
}

// LicenseAAXC performs the AAXC license request and decrypts the voucher.
func (c *Client) LicenseAAXC(ctx context.Context, asin string) (*AAXCLicense, error) {
	if !c.Auth.AccessTokenValid() && c.Auth.File.RefreshToken != "" {
		// Best effort: a stale bearer token should not block a signed request.
		_ = c.Auth.Refresh(ctx)
	}
	body := map[string]any{
		"supported_drm_types": []string{"Mpeg", "Adrm"},
		"quality":             "High",
		"consumption_type":    "Download",
		"response_groups":     "last_position_heard, pdf_url, content_reference",
	}
	headers := map[string]string{
		"X-Amzn-RequestId": randomHex40(),
		"X-ADP-SW":         SoftwareVersion,
		"X-ADP-Transport":  "WIFI",
		"X-ADP-LTO":        "120",
		"X-Device-Type-Id": DeviceType,
		"device_idiom":     "phone",
	}
	raw, _, err := c.APIPost(ctx, "content/"+asin+"/licenserequest", body, headers)
	if err != nil {
		return nil, err
	}
	var lr licenseResponse
	if err := json.Unmarshal(raw, &lr); err != nil {
		return nil, fmt.Errorf("audible: license JSON: %w", err)
	}
	cl := lr.ContentLicense
	if cl.StatusCode == "Denied" {
		var reasons []string
		for _, r := range cl.LicenseDenialReasons {
			reasons = append(reasons, r.RejectionReason+"/"+r.ValidationType+": "+r.Message)
		}
		return nil, fmt.Errorf("audible: license denied for %s: %s (%s)", asin, cl.Message, strings.Join(reasons, "; "))
	}
	if cl.ContentMetadata.ContentURL.OfflineURL == "" {
		return nil, fmt.Errorf("audible: license for %s has no offline_url", asin)
	}
	out := &AAXCLicense{
		URL:   cl.ContentMetadata.ContentURL.OfflineURL,
		Codec: cl.ContentMetadata.ContentReference.ContentFormat,
	}
	if cl.LicenseResponse != "" {
		v, err := aax.DecryptVoucher(
			cl.LicenseResponse,
			c.Auth.File.DeviceInfo.DeviceType,
			c.Auth.File.DeviceInfo.DeviceSerialNumber,
			c.Auth.File.CustomerInfo.UserID,
			asin,
		)
		if err != nil {
			return nil, err
		}
		key, err := hex16(v.Key)
		if err != nil {
			return nil, err
		}
		iv, err := hex16(v.IV)
		if err != nil {
			return nil, err
		}
		out.Voucher, out.Key, out.IV = v, key, iv
	}
	return out, nil
}

func randomHex40() string {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "0000000000000000000000000000000000000000"
	}
	return strings.ToUpper(hex.EncodeToString(b))
}

func hex16(s string) ([]byte, error) {
	b := make([]byte, 16)
	if len(s) != 32 {
		return nil, fmt.Errorf("audible: voucher key/iv must be 32 hex chars, got %d", len(s))
	}
	for i := 0; i < 16; i++ {
		v, err := strconv.ParseUint(s[i*2:i*2+2], 16, 8)
		if err != nil {
			return nil, fmt.Errorf("audible: bad voucher hex: %w", err)
		}
		b[i] = byte(v)
	}
	return b, nil
}
