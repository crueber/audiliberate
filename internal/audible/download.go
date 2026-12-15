package audible

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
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
		return "", RedactURLError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return "", fmt.Errorf("audible: AAX URL HTTP %d", resp.StatusCode)
	}
	loc := resp.Header.Get("Location")
	if loc == "" {
		return "", fmt.Errorf("audible: AAX URL response had no Location")
	}
	parsed, perr := validateDownloadURL(loc)
	if perr != nil {
		return "", perr
	}
	if strings.EqualFold(parsed.Hostname(), "cds.audible.com") && c.Auth.Domain != "" {
		if port := parsed.Port(); port != "" {
			parsed.Host = "cds.audible." + c.Auth.Domain + ":" + port
		} else {
			parsed.Host = "cds.audible." + c.Auth.Domain
		}
	}
	return parsed.String(), nil
}

// RedactURLError strips query parameters and fragments from *url.Error so
// pre-signed CDN URLs or auth tokens never leak into logs or SQLite errors.
func RedactURLError(err error) error {
	if err == nil {
		return nil
	}
	var ue *url.Error
	if !errors.As(err, &ue) {
		return err
	}
	clean := ue.URL
	if parsed, perr := url.Parse(ue.URL); perr == nil {
		parsed.RawQuery = ""
		parsed.ForceQuery = false
		parsed.Fragment = ""
		parsed.User = nil
		clean = parsed.String()
	}
	return &url.Error{Op: ue.Op, URL: clean, Err: ue.Err}
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// IsTrustedAudibleHost reports whether host is an Amazon or Audible domain.
func IsTrustedAudibleHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if host == "" {
		return false
	}
	for _, mp := range Marketplaces {
		for _, brand := range []string{"audible.", "amazon."} {
			suffix := brand + mp.Domain
			if host == suffix || strings.HasSuffix(host, "."+suffix) {
				return true
			}
		}
	}
	return false
}

func validateDownloadURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("audible: invalid download URL")
	}
	if u.Host == "" {
		return nil, fmt.Errorf("audible: download URL has no host")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return u, nil
	case "http":
		if isLoopbackHost(u.Hostname()) {
			return u, nil
		}
		return nil, fmt.Errorf("audible: refusing non-HTTPS download URL (%s)", u.Hostname())
	default:
		return nil, fmt.Errorf("audible: unsupported download scheme %q", u.Scheme)
	}
}

var defaultStreamTransport = &http.Transport{
	ResponseHeaderTimeout: 30 * time.Second,
	IdleConnTimeout:       90 * time.Second,
}

func (c *Client) streamClient() *http.Client {
	tr := http.RoundTripper(defaultStreamTransport)
	if c.HTTP != nil && c.HTTP.Transport != nil {
		tr = c.HTTP.Transport
	}
	return &http.Client{
		Timeout:   0,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("audible: too many redirects")
			}
			if _, err := validateDownloadURL(req.URL.String()); err != nil {
				return err
			}
			if !IsTrustedAudibleHost(req.URL.Hostname()) {
				req.Header.Del("x-adp-token")
				req.Header.Del("x-adp-alg")
				req.Header.Del("x-adp-signature")
			}
			return nil
		},
	}
}

// DownloadFile streams rawURL into dest, resuming a .part file when possible.
func (c *Client) DownloadFile(ctx context.Context, rawURL, dest string) (int64, error) {
	return c.DownloadFileWithProgress(ctx, rawURL, dest, nil)
}

// DownloadFileWithProgress streams rawURL into dest, resuming a .part file when
// possible and reporting throttled byte progress to onProgress.
func (c *Client) DownloadFileWithProgress(ctx context.Context, rawURL, dest string, onProgress func(written, total int64)) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return 0, err
	}
	const maxRetries = 2
	var lastErr error
	resetRange := false
	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 && !resetRange {
			delay := time.Duration(attempt) * time.Second
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-time.After(delay):
			}
		}
		resetRange = false
		n, retryable, needReset, err := c.downloadOnce(ctx, rawURL, dest, onProgress)
		if err == nil {
			return n, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return n, err
		}
		if needReset {
			_ = os.Remove(dest + ".part")
			resetRange = true
			continue
		}
		if !retryable {
			return n, err
		}
	}
	return 0, lastErr
}

func (c *Client) downloadOnce(ctx context.Context, rawURL, dest string, onProgress func(written, total int64)) (nTotal int64, retryable bool, resetRange bool, err error) {
	if _, verr := validateDownloadURL(rawURL); verr != nil {
		return 0, false, false, verr
	}
	part := dest + ".part"
	var start int64
	if st, err := os.Stat(part); err == nil {
		start = st.Size()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, false, false, RedactURLError(err)
	}
	req.Header.Set("User-Agent", c.UA)
	if start > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(start, 10)+"-")
	}
	if IsTrustedAudibleHost(req.URL.Hostname()) {
		if sig := c.Auth.Sign(http.MethodGet, req.URL.RequestURI(), nil); sig != nil {
			for k, v := range sig {
				req.Header.Set(k, v)
			}
		}
	}

	resp, err := c.streamClient().Do(req)
	if err != nil {
		return 0, true, false, RedactURLError(err)
	}
	defer resp.Body.Close()

	flags := os.O_CREATE | os.O_WRONLY
	var totalBytes int64
	switch {
	case start > 0 && resp.StatusCode == http.StatusPartialContent:
		flags |= os.O_APPEND
		if resp.ContentLength >= 0 {
			totalBytes = start + resp.ContentLength
		}
	case resp.StatusCode == http.StatusOK:
		start = 0
		flags |= os.O_TRUNC
		if resp.ContentLength >= 0 {
			totalBytes = resp.ContentLength
		}
	case start > 0 && resp.StatusCode == http.StatusRequestedRangeNotSatisfiable:
		return 0, true, true, fmt.Errorf("audible: download HTTP %d", resp.StatusCode)
	case resp.StatusCode >= 500 && resp.StatusCode < 600:
		return 0, true, false, fmt.Errorf("audible: download HTTP %d", resp.StatusCode)
	default:
		return 0, false, false, fmt.Errorf("audible: download HTTP %d", resp.StatusCode)
	}

	f, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return 0, false, false, err
	}
	var dst io.Writer = f
	var pw *progressWriter
	if onProgress != nil {
		pw = &progressWriter{
			w:          f,
			written:    start,
			total:      totalBytes,
			onProgress: onProgress,
			lastEmit:   time.Now(),
		}
		dst = pw
		onProgress(start, totalBytes)
	}
	n, copyErr := io.Copy(dst, resp.Body)
	if cerr := f.Close(); copyErr == nil {
		copyErr = cerr
	}
	if copyErr != nil {
		return start + n, true, false, RedactURLError(copyErr)
	}
	if pw != nil {
		onProgress(start+n, totalBytes)
	}
	if err := os.Rename(part, dest); err != nil {
		return start + n, false, false, err
	}
	return start + n, false, false, nil
}

type progressWriter struct {
	w          io.Writer
	written    int64
	total      int64
	sinceEmit  int64
	lastEmit   time.Time
	onProgress func(written, total int64)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	if n > 0 {
		p.written += int64(n)
		p.sinceEmit += int64(n)
		now := time.Now()
		if p.sinceEmit >= 256<<10 || now.Sub(p.lastEmit) >= 150*time.Millisecond {
			p.sinceEmit = 0
			p.lastEmit = now
			p.onProgress(p.written, p.total)
		}
	}
	return n, err
}

// Chapter represents a chapter marker returned by Audible's chapter_info API.
type Chapter struct {
	Title         string `json:"title"`
	StartOffsetMs int64  `json:"start_offset_ms"`
	LengthMs      int64  `json:"length_ms"`
}

// AAXCLicense is the result of a successful license request.
type AAXCLicense struct {
	URL      string
	DRMType  string
	Codec    string
	PDFURL   string
	Chapters []Chapter
	Voucher  *aax.Voucher
	Key      []byte
	IV       []byte
}

type apiChapter struct {
	Title         string       `json:"title"`
	StartOffsetMs int64        `json:"start_offset_ms"`
	LengthMs      int64        `json:"length_ms"`
	Chapters      []apiChapter `json:"chapters"`
}

type licenseResponse struct {
	ContentLicense struct {
		StatusCode      string `json:"status_code"`
		Message         string `json:"message"`
		ASIN            string `json:"asin"`
		DRMType         string `json:"drm_type"`
		LicenseResponse string `json:"license_response"`
		PDFURL          string `json:"pdf_url"`
		ContentMetadata struct {
			PDFURL     string `json:"pdf_url"`
			ContentURL struct {
				OfflineURL string `json:"offline_url"`
			} `json:"content_url"`
			ContentReference struct {
				ContentFormat string `json:"content_format"`
			} `json:"content_reference"`
			ChapterInfo struct {
				BrandIntroDurationMs int64        `json:"brand_intro_duration_ms"`
				BrandOutroDurationMs int64        `json:"brand_outro_duration_ms"`
				RuntimeLengthMs      int64        `json:"runtime_length_ms"`
				Chapters             []apiChapter `json:"chapters"`
			} `json:"chapter_info"`
		} `json:"content_metadata"`
		LicenseDenialReasons []struct {
			Message         string `json:"message"`
			RejectionReason string `json:"rejectionReason"`
			ValidationType  string `json:"validationType"`
		} `json:"license_denial_reasons"`
	} `json:"content_license"`
}

func flattenAPIChapters(list []apiChapter, out *[]Chapter) {
	for _, ch := range list {
		title := strings.TrimSpace(ch.Title)
		if title != "" || ch.LengthMs > 0 {
			*out = append(*out, Chapter{
				Title:         title,
				StartOffsetMs: ch.StartOffsetMs,
				LengthMs:      ch.LengthMs,
			})
		}
		if len(ch.Chapters) > 0 {
			flattenAPIChapters(ch.Chapters, out)
		}
	}
}

// LicenseAAXC performs the content license request and decrypts the voucher when
// Audible returns Adrm (AAXC), or passes through unencrypted Mpeg metadata.
func (c *Client) LicenseAAXC(ctx context.Context, asin string) (*AAXCLicense, error) {
	if asin == "" || strings.ContainsAny(asin, "/\\?#") {
		return nil, fmt.Errorf("audible: invalid ASIN %q", asin)
	}
	if !c.Auth.AccessTokenValid() && c.Auth.File.RefreshToken != "" {
		// Best effort: a stale bearer token should not block a signed request.
		_ = c.Auth.Refresh(ctx)
	}
	body := map[string]any{
		"supported_drm_types": []string{"Mpeg", "Adrm"},
		"quality":             "High",
		"consumption_type":    "Download",
		"response_groups":     "last_position_heard, pdf_url, content_reference, chapter_info",
	}
	deviceType := c.Auth.File.DeviceInfo.DeviceType
	if deviceType == "" {
		deviceType = DeviceType
	}
	headers := map[string]string{
		"X-Amzn-RequestId": randomHex40(),
		"X-ADP-SW":         SoftwareVersion,
		"X-ADP-Transport":  "WIFI",
		"X-ADP-LTO":        "120",
		"X-Device-Type-Id": deviceType,
		"device_idiom":     "phone",
	}
	raw, _, err := c.APIPost(ctx, "content/"+url.PathEscape(asin)+"/licenserequest", body, headers)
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
	pdfURL := strings.TrimSpace(cl.ContentMetadata.PDFURL)
	if pdfURL == "" {
		pdfURL = strings.TrimSpace(cl.PDFURL)
	}
	var chapters []Chapter
	flattenAPIChapters(cl.ContentMetadata.ChapterInfo.Chapters, &chapters)
	out := &AAXCLicense{
		URL:      cl.ContentMetadata.ContentURL.OfflineURL,
		DRMType:  cl.DRMType,
		Codec:    cl.ContentMetadata.ContentReference.ContentFormat,
		PDFURL:   pdfURL,
		Chapters: chapters,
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
