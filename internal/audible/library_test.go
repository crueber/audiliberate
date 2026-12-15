package audible

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPickAAXCodec(t *testing.T) {
	item := LibraryItem{AvailableCodecs: []Codec{
		{Name: "aax_22_32", EnhancedCodec: "LC_32_22050_stereo"},
		{Name: "aax_22_64", EnhancedCodec: "LC_64_22050_stereo"},
		{Name: "aax_44_64", EnhancedCodec: "LC_64_44100_stereo"},
		{Name: "aax_44_128", EnhancedCodec: "LC_128_44100_stereo"},
		{Name: "mp4_44_128", EnhancedCodec: "LC_128_44100_stereo"},
	}}
	name, enhanced, ok := PickAAXCodec(item)
	if !ok {
		t.Fatal("expected an AAX codec")
	}
	if name != "AAX_44_128" || enhanced != "LC_128_44100_stereo" {
		t.Fatalf("got %q / %q", name, enhanced)
	}
}

func TestPickAAXCodecNone(t *testing.T) {
	item := LibraryItem{AvailableCodecs: []Codec{
		{Name: "mp4_44_128", EnhancedCodec: "LC_128_44100_stereo"},
	}}
	if _, _, ok := PickAAXCodec(item); ok {
		t.Fatal("expected no AAX codec")
	}
}

func TestDomainForLocale(t *testing.T) {
	cases := map[string]string{
		"us": "com",
		"uk": "co.uk",
		"gb": "co.uk",
		"au": "com.au",
		"jp": "co.jp",
		"br": "com.br",
		"de": "de",
		"ca": "ca",
	}
	for locale, want := range cases {
		got, ok := domainForLocale(locale)
		if !ok || got != want {
			t.Errorf("domainForLocale(%q) = (%q, %v), want (%q, true)", locale, got, ok, want)
		}
	}
	for _, bad := range []string{"com@attacker.com", "evil.com/x#", "zz"} {
		if _, ok := domainForLocale(bad); ok {
			t.Errorf("domainForLocale(%q) should fail", bad)
		}
		if _, err := AuthFromFile(AuthFile{LocaleCode: bad, RefreshToken: "r"}, ""); err == nil {
			t.Errorf("AuthFromFile(%q) should reject untrusted locale", bad)
		}
	}
	af := AuthFile{LocaleCode: "au", RefreshToken: "r"}
	auth, err := AuthFromFile(af, "com.au")
	if err != nil {
		t.Fatal(err)
	}
	if auth.Domain != "com.au" {
		t.Fatalf("AuthFromFile domain=%q, want com.au", auth.Domain)
	}
	authExplicit, err := AuthFromFile(af, "co.uk")
	if err != nil {
		t.Fatal(err)
	}
	if authExplicit.Domain != "co.uk" {
		t.Fatalf("explicit domain overridden: got %q, want co.uk", authExplicit.Domain)
	}
}

func TestRecentLibraryAndMissingTotalCountPagination(t *testing.T) {
	var seenSort, seenGroups string
	var pages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		seenSort = q.Get("sort_by")
		seenGroups = q.Get("response_groups")
		page := q.Get("page")
		pages = append(pages, page)
		w.Header().Set("Content-Type", "application/json")
		switch page {
		case "1":
			_, _ = w.Write([]byte(`{"items":[{"asin":"B001","title":"Book 1","library_status":{"date_added":"2026-12-10T00:00:00Z"}},{"asin":"B002","title":"Book 2"}]}`))
		case "2":
			_, _ = w.Write([]byte(`{"items":[{"asin":"B003","title":"Book 3"}]}`))
		default:
			_, _ = w.Write([]byte(`{"items":[]}`))
		}
	}))
	defer srv.Close()

	auth := &Auth{
		File:    AuthFile{AccessToken: "tok", Expires: 9999999999},
		Domain:  "com",
		BaseURL: srv.URL,
	}
	client := New(auth)

	recent, err := client.RecentLibrary(context.Background(), 20)
	if err != nil {
		t.Fatal(err)
	}
	if seenSort != "-PurchaseDate" {
		t.Fatalf("sort_by=%q, want -PurchaseDate", seenSort)
	}
	if !strings.Contains(seenGroups, "library_status") {
		t.Fatalf("response_groups=%q missing library_status", seenGroups)
	}
	if len(recent) != 2 || recent[0].LibraryStatus.DateAdded != "2026-12-10T00:00:00Z" {
		t.Fatalf("unexpected recent items: %+v", recent)
	}

	// Missing total-count header with pageSize=2 must still fetch page 2.
	pages = nil
	all, err := client.FullLibrary(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 3 {
		t.Fatalf("FullLibrary got %d items, want 3 (pages=%v)", len(all), pages)
	}
}

func TestDownloadFileWithProgressAnd416Reset(t *testing.T) {
	payload := []byte("0123456789abcdef")
	var requests int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.Header.Get("Range") != "" && requests == 1 {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Length", "16")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "book.aaxc")
	// Pre-populate stale oversized .part file to trigger HTTP 416.
	if err := os.WriteFile(dest+".part", make([]byte, 1024), 0o644); err != nil {
		t.Fatal(err)
	}

	client := New(&Auth{File: AuthFile{AccessToken: "tok", Expires: 9999999999}})
	var progressCalls int
	var lastWritten, lastTotal int64
	n, err := client.DownloadFileWithProgress(context.Background(), srv.URL+"/book.aaxc", dest, func(written, total int64) {
		progressCalls++
		lastWritten = written
		lastTotal = total
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != int64(len(payload)) {
		t.Fatalf("downloaded %d bytes, want %d", n, len(payload))
	}
	if requests != 2 {
		t.Fatalf("expected 2 requests (416 then 200), got %d", requests)
	}
	if progressCalls == 0 || lastWritten != 16 || lastTotal != 16 {
		t.Fatalf("unexpected progress: calls=%d written=%d total=%d", progressCalls, lastWritten, lastTotal)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("dest content=%q err=%v", got, err)
	}
}

func TestDownloadURLValidationAndRedaction(t *testing.T) {
	if _, err := validateDownloadURL("http://cdn.example.com/book.aaxc"); err == nil {
		t.Fatal("expected non-loopback HTTP URL to be rejected")
	}
	if _, err := validateDownloadURL("file:///etc/passwd"); err == nil {
		t.Fatal("expected file:// URL to be rejected")
	}
	if _, err := validateDownloadURL("https://cdn.example.com/book.aaxc"); err != nil {
		t.Fatalf("unexpected error for https URL: %v", err)
	}
	uErr := &url.Error{
		Op:  "Get",
		URL: "https://cdn.example.com/book.aaxc?Signature=SECRET&Expires=999",
		Err: errors.New("connection reset"),
	}
	redacted := RedactURLError(uErr).Error()
	if strings.Contains(redacted, "SECRET") || strings.Contains(redacted, "Signature") {
		t.Fatalf("query string leaked in redacted error: %q", redacted)
	}
	if !IsTrustedAudibleHost("api.audible.com") || IsTrustedAudibleHost("evil.com") {
		t.Fatal("unexpected IsTrustedAudibleHost result")
	}
}

func TestLicenseAAXCParsesMpegPDFAndChapters(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"content_license": {
				"status_code": "Granted",
				"drm_type": "Mpeg",
				"content_metadata": {
					"pdf_url": "https://cds.audible.com/companion.pdf",
					"content_url": {"offline_url": "https://cds.audible.com/book.m4a"},
					"content_reference": {"content_format": "M4A"},
					"chapter_info": {
						"chapters": [
							{"title": "Opening Credits", "start_offset_ms": 0, "length_ms": 15000},
							{"title": "Chapter 1", "start_offset_ms": 15000, "length_ms": 60000, "chapters": [
								{"title": "Part A", "start_offset_ms": 15000, "length_ms": 30000}
							]}
						]
					}
				}
			}
		}`))
	}))
	defer srv.Close()

	a := &Auth{
		BaseURL: srv.URL,
		Domain:  "com",
		File:    AuthFile{AccessToken: "tok", Expires: 9999999999},
	}
	a.File.DeviceInfo.DeviceSerialNumber = "SERIAL"
	c := New(a)
	lic, err := c.LicenseAAXC(context.Background(), "B000MPEG01")
	if err != nil {
		t.Fatal(err)
	}
	if lic.DRMType != "Mpeg" || lic.URL != "https://cds.audible.com/book.m4a" || lic.PDFURL != "https://cds.audible.com/companion.pdf" {
		t.Fatalf("unexpected license: %+v", lic)
	}
	if len(lic.Key) != 0 || len(lic.IV) != 0 {
		t.Fatalf("expected empty voucher key/iv for Mpeg, got %x/%x", lic.Key, lic.IV)
	}
	if len(lic.Chapters) != 3 || lic.Chapters[0].Title != "Opening Credits" || lic.Chapters[2].Title != "Part A" {
		t.Fatalf("unexpected flattened chapters: %+v", lic.Chapters)
	}
}

func TestFullLibraryJSONTotalResultsWithoutHeader(t *testing.T) {
	var pages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		pages = append(pages, page)
		w.Header().Set("Content-Type", "application/json")
		switch page {
		case "1":
			_, _ = w.Write([]byte(`{"total_results":4,"items":[{"asin":"B001","title":"Book 1"},{"asin":"B002","title":"Book 2"}]}`))
		case "2":
			_, _ = w.Write([]byte(`{"total_results":4,"items":[{"asin":"B003","title":"Book 3"},{"asin":"B004","title":"Book 4"}]}`))
		default:
			_, _ = w.Write([]byte(`{"total_results":4,"items":[]}`))
		}
	}))
	defer srv.Close()

	client := New(&Auth{
		File:    AuthFile{AccessToken: "tok", Expires: 9999999999},
		Domain:  "com",
		BaseURL: srv.URL,
	})
	items, err := client.FullLibrary(context.Background(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 {
		t.Fatalf("got %d items, want 4", len(items))
	}
	if strings.Join(pages, ",") != "1,2" {
		t.Fatalf("pages=%v, want [1 2] (stop once total_results reached)", pages)
	}
}

func TestFullLibraryServerCappedPageSizeWithoutTotals(t *testing.T) {
	var pages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		pages = append(pages, page)
		w.Header().Set("Content-Type", "application/json")
		switch page {
		case "1":
			_, _ = w.Write([]byte(`{"items":[{"asin":"B001","title":"Book 1"},{"asin":"B002","title":"Book 2"}]}`))
		case "2":
			_, _ = w.Write([]byte(`{"items":[{"asin":"B003","title":"Book 3"},{"asin":"B004","title":"Book 4"}]}`))
		case "3":
			_, _ = w.Write([]byte(`{"items":[{"asin":"B005","title":"Book 5"},{"asin":"B006","title":"Book 6"}]}`))
		default:
			_, _ = w.Write([]byte(`{"items":[]}`))
		}
	}))
	defer srv.Close()

	client := New(&Auth{
		File:    AuthFile{AccessToken: "tok", Expires: 9999999999},
		Domain:  "com",
		BaseURL: srv.URL,
	})
	items, err := client.FullLibrary(context.Background(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 6 {
		t.Fatalf("got %d items, want 6 (pages=%v)", len(items), pages)
	}
	if strings.Join(pages, ",") != "1,2,3,4" {
		t.Fatalf("pages=%v, want [1 2 3 4]", pages)
	}
}

func TestFullLibraryRepeatingPageTerminatesCleanly(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[{"asin":"B001","title":"Book 1"},{"asin":"B002","title":"Book 2"}]}`))
	}))
	defer srv.Close()

	client := New(&Auth{
		File:    AuthFile{AccessToken: "tok", Expires: 9999999999},
		Domain:  "com",
		BaseURL: srv.URL,
	})
	items, err := client.FullLibrary(context.Background(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2 deduplicated items", len(items))
	}
	if calls != 2 {
		t.Fatalf("server called %d times, want 2 (page 1 + repeated page 2)", calls)
	}
}
