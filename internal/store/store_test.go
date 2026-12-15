package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"audiliberate/internal/audible"
)

func TestStoreMigrateV1ToV2AndAuthRoundTrip(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	// Simulate an existing v1 database missing v2 columns.
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	v1Schema := `
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE auth (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	marketplace TEXT NOT NULL, locale_code TEXT, adp_token TEXT, device_private_key TEXT,
	access_token TEXT, refresh_token TEXT, expires REAL, website_cookies TEXT, store_cookie TEXT,
	device_name TEXT, device_serial TEXT, device_type TEXT, customer_id TEXT, customer_name TEXT,
	activation_bytes TEXT, updated_at TEXT NOT NULL
);
CREATE TABLE books (
	asin TEXT PRIMARY KEY, parent_asin TEXT, title TEXT, subtitle TEXT, authors_json TEXT,
	narrators_json TEXT, series_title TEXT, series_sequence TEXT, publisher TEXT, description TEXT,
	copyright TEXT, genre TEXT, release_date TEXT, purchase_date TEXT, date_added TEXT,
	runtime_min INTEGER, delivery_type TEXT, content_type TEXT, is_ayce INTEGER, codecs_json TEXT,
	cover_url TEXT, pdf_url TEXT, raw_json TEXT, status TEXT NOT NULL DEFAULT 'new',
	output_path TEXT, output_bytes INTEGER, duration REAL, chapters INTEGER, has_cover INTEGER,
	mode TEXT, error TEXT, first_seen_at TEXT NOT NULL, last_seen_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
PRAGMA user_version = 1;`
	if _, err := raw.Exec(v1Schema); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	raw.Close()

	st, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var ver int
	if err := st.db.QueryRow("PRAGMA user_version").Scan(&ver); err != nil || ver != 3 {
		t.Fatalf("user_version=%d err=%v, want 3", ver, err)
	}

	af := audible.AuthFile{
		RefreshToken: "refresh-tok",
		WithUsername: true,
		LocaleCode:   "au",
	}
	af.DeviceInfo.DeviceSerialNumber = "SERIAL123"
	if err := st.SaveAuth(&af, "au"); err != nil {
		t.Fatal(err)
	}
	loaded, mp, err := st.LoadAuth()
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.WithUsername || mp != "au" {
		t.Fatalf("WithUsername=%v mp=%q, want true / au", loaded.WithUsername, mp)
	}
	authObj, err := st.Auth()
	if err != nil {
		t.Fatal(err)
	}
	if authObj.Domain != "com.au" {
		t.Fatalf("Auth().Domain=%q, want com.au", authObj.Domain)
	}
}

func TestListRecentBooksAndStagedTransitions(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "recent.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var items []audible.LibraryItem
	for i := 1; i <= 25; i++ {
		it := audible.LibraryItem{
			ASIN:                 fmt.Sprintf("B%03d", i),
			Title:                fmt.Sprintf("Book %02d", i),
			Authors:              []audible.Name{{Name: "Jane Doe"}},
			PurchaseDate:         fmt.Sprintf("2026-11-%02dT10:00:00Z", i),
			ContentDeliveryType:  "SinglePartBook",
			ContentType:          "Product",
			PublisherName:        "Pub",
			MerchandisingSummary: "Desc",
		}
		if i == 5 {
			// Recent library_status.date_added should bubble Book 05 above older purchase dates.
			it.LibraryStatus.DateAdded = "2026-12-14T12:00:00Z"
		}
		items = append(items, it)
	}
	// Add a podcast that should always be excluded.
	items = append(items, audible.LibraryItem{
		ASIN:                "POD01",
		Title:               "Daily Podcast",
		PurchaseDate:        "2026-12-15T00:00:00Z",
		ContentDeliveryType: "PodcastParent",
		ContentType:         "Podcast",
	})
	if err := st.UpsertBooks(items); err != nil {
		t.Fatal(err)
	}

	recent, err := st.ListRecentBooks(20, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(recent) != 20 {
		t.Fatalf("ListRecentBooks(20) len=%d, want 20", len(recent))
	}
	if recent[0].ASIN != "B005" {
		t.Fatalf("first recent ASIN=%q, want B005 (newest date_added)", recent[0].ASIN)
	}
	if recent[1].ASIN != "B025" {
		t.Fatalf("second recent ASIN=%q, want B025", recent[1].ASIN)
	}
	for _, b := range recent {
		if b.ASIN == "POD01" {
			t.Fatal("podcast should be excluded")
		}
	}

	// Verify ToItem keeps publisher & description.
	if it := recent[0].ToItem(); it.PublisherName != "Pub" || it.MerchandisingSummary != "Desc" {
		t.Fatalf("ToItem lost metadata: %+v", it)
	}

	// Verify search filter.
	found, err := st.ListRecentBooks(20, "Book 03")
	if err != nil || len(found) != 1 || found[0].ASIN != "B003" {
		t.Fatalf("search Book 03: got %+v err=%v", found, err)
	}

	// Verify 3-stage state transitions.
	if err := st.UpdateBookDownloaded("B025", "/work/B025.aaxc", "/work/B025.voucher.json", "/work/cover.jpg", "aaxc"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateBookStagedExtras("B025", "/work/B025.chapters.json", "/work/B025.pdf"); err != nil {
		t.Fatal(err)
	}
	b, err := st.GetBook("B025")
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != StatusDownloaded || b.StagedSourcePath != "/work/B025.aaxc" || b.StagedVoucherPath != "/work/B025.voucher.json" ||
		b.StagedChaptersPath != "/work/B025.chapters.json" || b.StagedPDFPath != "/work/B025.pdf" || !b.HasPDF {
		t.Fatalf("unexpected downloaded book: %+v", b)
	}

	if err := st.UpdateBookConverted("B025", "/work/B025.m4b", 12345, 60.5, 4, true, "aaxc"); err != nil {
		t.Fatal(err)
	}
	b, _ = st.GetBook("B025")
	if b.Status != StatusConverted || b.StagedM4BPath != "/work/B025.m4b" || b.OutputBytes != 12345 || b.Chapters != 4 || !b.HasCover {
		t.Fatalf("unexpected converted book: %+v", b)
	}

	if err := st.UpdateBookMoved("B025", "/lib/Jane Doe/Book 25/Book 25.m4b", 12345, 60.5, 4, true, "aaxc", true); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateBookPDFOutput("B025", "/lib/Jane Doe/Book 25/Book 25.pdf"); err != nil {
		t.Fatal(err)
	}
	b, _ = st.GetBook("B025")
	if b.Status != StatusDone || b.OutputPath != "/lib/Jane Doe/Book 25/Book 25.m4b" || b.OutputPDFPath != "/lib/Jane Doe/Book 25/Book 25.pdf" ||
		b.StagedM4BPath != "" || b.StagedSourcePath != "" || b.StagedPDFPath != "" || b.StagedChaptersPath != "" {
		t.Fatalf("unexpected moved book: %+v", b)
	}
	if !st.HasOutputPath("/lib/Jane Doe/Book 25/Book 25.m4b") || !st.HasOutputPath("/lib/Jane Doe/Book 25/Book 25.pdf") || st.HasOutputPath("/etc/passwd") {
		t.Fatalf("HasOutputPath unexpected result")
	}

	// ResetBook clears pipeline & output state while keeping catalog metadata & pdf_url.
	if err := st.UpsertParts("B025", []audible.LibraryItem{{ASIN: "B025_P1", RuntimeLengthMin: 30}}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdatePart("B025", "B025_P1", StatusDone, "/work/p1.aax", "/work/p1.m4b", "", 1024); err != nil {
		t.Fatal(err)
	}
	if err := st.ResetBook("B025"); err != nil {
		t.Fatalf("ResetBook: %v", err)
	}
	b, err = st.GetBook("B025")
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != StatusNew || b.OutputPath != "" || b.OutputPDFPath != "" || b.OutputBytes != 0 || b.Chapters != 0 || b.HasCover {
		t.Fatalf("unexpected book after ResetBook: %+v", b)
	}
	if b.Title != "Book 25" {
		t.Fatalf("catalog title lost on ResetBook: %+v", b)
	}
	parts, err := st.ListParts("B025")
	if err != nil || len(parts) != 1 || parts[0].Status != StatusNew || parts[0].SourcePath != "" || parts[0].OutputPath != "" {
		t.Fatalf("expected parts reset to new, got parts=%+v err=%v", parts, err)
	}
	if err := st.ResetBook("DOESNOTEXIST"); err == nil {
		t.Fatal("expected error resetting unknown ASIN")
	}
}

func TestValidASINAndDBPermissions(t *testing.T) {
	for _, good := range []string{"B001234567", "B09XYZ_1-2", "123456"} {
		if !ValidASIN(good) {
			t.Fatalf("ValidASIN(%q) = false, want true", good)
		}
	}
	for _, bad := range []string{"", "../evil", "a/b", "a\\b", ".", "..", "ASIN space", strings.Repeat("A", 65)} {
		if ValidASIN(bad) {
			t.Fatalf("ValidASIN(%q) = true, want false", bad)
		}
	}

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "sub", "audiliberate.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	fi, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("db file mode=%o, want 0600", fi.Mode().Perm())
	}
}

func TestSyncFullPaginationWithoutTotalHeaderAndCountLibraryBooks(t *testing.T) {
	var pages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		pages = append(pages, page)
		w.Header().Set("Content-Type", "application/json")
		switch page {
		case "1":
			_, _ = w.Write([]byte(`{"items":[{"asin":"B001","title":"Book 1","content_type":"Product","content_delivery_type":"SinglePartBook"},{"asin":"B002","title":"Book 2","content_type":"Product","content_delivery_type":"SinglePartBook"}]}`))
		case "2":
			_, _ = w.Write([]byte(`{"items":[{"asin":"B003","title":"Book 3","content_type":"Product","content_delivery_type":"SinglePartBook"},{"asin":"POD01","title":"Podcast","content_type":"Podcast","content_delivery_type":"PodcastParent"}]}`))
		default:
			_, _ = w.Write([]byte(`{"items":[]}`))
		}
	}))
	defer srv.Close()

	st, err := Open(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	client := audible.New(&audible.Auth{
		File:    audible.AuthFile{AccessToken: "tok", Expires: 9999999999},
		Domain:  "com",
		BaseURL: srv.URL,
	})
	res, err := st.Sync(context.Background(), client, true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Fetched != 4 || res.New != 4 || !res.Full {
		t.Fatalf("unexpected sync result: %+v", res)
	}
	if strings.Join(pages, ",") != "1,2,3" {
		t.Fatalf("pages=%v, want [1 2 3]", pages)
	}
	if st.GetMeta("last_full_sync") == "" {
		t.Fatal("expected last_full_sync to be set")
	}
	if got := st.CountBooks(); got != 4 {
		t.Fatalf("CountBooks()=%d, want 4", got)
	}
	if got := st.CountLibraryBooks(); got != 3 {
		t.Fatalf("CountLibraryBooks()=%d, want 3 (excluding podcast)", got)
	}
}
