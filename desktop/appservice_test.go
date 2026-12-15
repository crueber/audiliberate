package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"audiliberate/internal/audible"
	"audiliberate/internal/store"
)

func TestListBooksRecent20AndStagedFallback(t *testing.T) {
	svc := newTestService(t)

	var items []audible.LibraryItem
	for i := 1; i <= 25; i++ {
		items = append(items, audible.LibraryItem{
			ASIN:                fmt.Sprintf("B%03d", i),
			Title:               fmt.Sprintf("Book %02d", i),
			Authors:             []audible.Name{{Name: "Alice Author"}},
			PurchaseDate:        fmt.Sprintf("2026-10-%02dT00:00:00Z", i),
			ContentDeliveryType: "SinglePartBook",
			ContentType:         "Product",
		})
	}
	items = append(items, audible.LibraryItem{
		ASIN:                "POD99",
		Title:               "Podcast Episode",
		PurchaseDate:        "2026-12-01T00:00:00Z",
		ContentDeliveryType: "PodcastParent",
		ContentType:         "Podcast",
	})
	if err := svc.db.UpsertBooks(items); err != nil {
		t.Fatal(err)
	}
	if err := svc.db.UpdateBookStagedExtras("B025", "", filepath.Join(svc.cfg.WorkDir, "B025.pdf")); err != nil {
		t.Fatal(err)
	}

	// Mark B025 as downloaded with a real staged file, and B024 as converted with a missing staged file.
	srcPath := filepath.Join(svc.cfg.WorkDir, "B025.aaxc")
	if err := os.WriteFile(srcPath, []byte("aaxc"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := svc.db.UpdateBookDownloaded("B025", srcPath, "", "", "aaxc"); err != nil {
		t.Fatal(err)
	}
	if err := svc.db.UpdateBookConverted("B024", filepath.Join(svc.cfg.WorkDir, "missing.m4b"), 100, 10, 1, false, "aaxc"); err != nil {
		t.Fatal(err)
	}

	rows, err := svc.ListBooks(20, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 20 {
		t.Fatalf("ListBooks(20) len=%d, want 20", len(rows))
	}
	if rows[0].ASIN != "B025" || rows[0].Status != store.StatusDownloaded || !rows[0].HasPDF {
		t.Fatalf("first row=%+v, want B025 downloaded with HasPDF=true", rows[0])
	}
	if rows[1].ASIN != "B024" || rows[1].Status != store.StatusNew || rows[1].HasPDF {
		t.Fatalf("second row=%+v, want B024 downgraded to new when staged file missing and HasPDF=false", rows[1])
	}
	for _, r := range rows {
		if r.ASIN == "POD99" {
			t.Fatal("podcast should be excluded")
		}
	}
}

func TestSaveSettingsPreservesNamingAndKeepSource(t *testing.T) {
	svc := newTestService(t)
	lib := filepath.Join(t.TempDir(), "MyBooks")
	work := filepath.Join(t.TempDir(), "MyWork")

	if err := svc.SaveSettings(lib, work, "aaxc", "uk", "{author}/{series}/{title}/{title}.m4b", true, false); err != nil {
		t.Fatal(err)
	}
	st := svc.State()
	if st.LibraryDir != lib || st.WorkDir != work || st.Prefer != "aaxc" || st.Marketplace != "uk" {
		t.Fatalf("unexpected state paths/prefs: %+v", st)
	}
	if st.Naming != "{author}/{series}/{title}/{title}.m4b" || !st.KeepSource || st.CheckUpdates {
		t.Fatalf("Naming=%q KeepSource=%v CheckUpdates=%v, want preserved", st.Naming, st.KeepSource, st.CheckUpdates)
	}
}

func TestPreviewNaming(t *testing.T) {
	svc := newTestService(t)
	got := svc.PreviewNaming("Brandon Sanderson", "Mistborn", "", "", "")
	want := filepath.Join(svc.cfg.LibraryDir, "Brandon Sanderson", "Mistborn", "Mistborn.m4b")
	if got != want {
		t.Fatalf("PreviewNaming=%q, want %q", got, want)
	}
}

func TestLoadConfigToleratesLegacyFields(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	cfgDir := filepath.Dir(configPath())
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if rel, err := filepath.Rel(dir, cfgDir); err == nil && !filepath.IsAbs(rel) && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		legacy := `{
			"libraryDir": "/tmp/books",
			"marketplace": "CA",
			"schedule": {"enabled": true, "dailyAt": "03:30"},
			"closeToTray": true,
			"autostart": true
		}`
		if err := os.WriteFile(configPath(), []byte(legacy), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg := loadConfig()
		if cfg.LibraryDir != "/tmp/books" || cfg.Marketplace != "ca" || cfg.RecentLimit != 20 {
			t.Fatalf("unexpected loaded legacy config: %+v", cfg)
		}
	}
}

func TestOpenURLAndMaplandingRejectUntrusted(t *testing.T) {
	svc := newTestService(t)
	for _, u := range []string{
		"file:///etc/passwd",
		"javascript:alert(1)",
		"http://www.amazon.com/ap/signin",
		"https://evil.example/ap/signin",
	} {
		if err := svc.OpenURL(u); err == nil {
			t.Fatalf("OpenURL(%q) succeeded, want error", u)
		}
	}
	for _, u := range []string{
		"https://evil.com/ap/maplanding?openid.oa2.authorization_code=abc",
		"http://www.amazon.com/ap/maplanding?openid.oa2.authorization_code=abc",
	} {
		if _, err := normalizeMaplanding(u); err == nil {
			t.Fatalf("normalizeMaplanding(%q) succeeded, want error", u)
		}
	}
}

func TestRevealRejectsOutsideAndFlags(t *testing.T) {
	svc := newTestService(t)
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		outside,
		"/etc/passwd",
		"-a",
		`\\server\share\file`,
	} {
		if err := svc.Reveal(p); err == nil {
			t.Fatalf("Reveal(%q) succeeded, want error", p)
		}
	}
}

func TestSaveSettingsRejectsUnsafeDirs(t *testing.T) {
	svc := newTestService(t)
	base := t.TempDir()
	lib := filepath.Join(base, "Audiobooks")
	if err := svc.SaveSettings(lib, lib, "best", "us", "", false, true); err == nil {
		t.Fatal("expected error when workDir == libraryDir")
	}
	if err := svc.SaveSettings(lib, base, "best", "us", "", false, true); err == nil {
		t.Fatal("expected error when workDir contains libraryDir")
	}
}

func TestAppStateFullSyncedAndBookCountExcludesPodcasts(t *testing.T) {
	svc := newTestService(t)

	items := []audible.LibraryItem{
		{
			ASIN:                "B001",
			Title:               "Book 1",
			ContentDeliveryType: "SinglePartBook",
			ContentType:         "Product",
		},
		{
			ASIN:                "B002",
			Title:               "Book 2",
			ContentDeliveryType: "MultiPartBook",
			ContentType:         "Product",
		},
		{
			ASIN:                "POD01",
			Title:               "Podcast 1",
			ContentDeliveryType: "PodcastParent",
			ContentType:         "Podcast",
		},
	}
	if err := svc.db.UpsertBooks(items); err != nil {
		t.Fatal(err)
	}

	st := svc.State()
	if st.FullSynced {
		t.Fatalf("FullSynced=%v before last_full_sync set, want false", st.FullSynced)
	}
	if st.LastFullSync != "" {
		t.Fatalf("LastFullSync=%q, want empty", st.LastFullSync)
	}
	if st.BookCount != 2 {
		t.Fatalf("BookCount=%d, want 2 (excluding podcast)", st.BookCount)
	}

	if err := svc.db.SetMeta("last_full_sync", "2026-12-15T12:00:00Z"); err != nil {
		t.Fatal(err)
	}
	st = svc.State()
	if !st.FullSynced {
		t.Fatalf("FullSynced=%v after last_full_sync set, want true", st.FullSynced)
	}
	if st.LastFullSync != "2026-12-15T12:00:00Z" {
		t.Fatalf("LastFullSync=%q, want 2026-12-15T12:00:00Z", st.LastFullSync)
	}
}

func TestSignInInAppCancelAndConcurrency(t *testing.T) {
	svc := newTestService(t)
	started := make(chan authWindowConfig, 1)
	svc.openAuthWin = func(ctx context.Context, cfg authWindowConfig) (string, error) {
		started <- cfg
		<-ctx.Done()
		return "", errAuthWindowCancelled
	}

	errCh := make(chan error, 1)
	go func() {
		_, err := svc.SignInInApp("us")
		errCh <- err
	}()

	var seenCfg authWindowConfig
	select {
	case seenCfg = <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("SignInInApp did not invoke openAuthWin")
	}
	if !strings.HasPrefix(seenCfg.URL, "https://www.amazon.com/ap/signin") {
		t.Fatalf("unexpected login URL passed to auth window: %q", seenCfg.URL)
	}

	// Second concurrent SignInInApp call must fail cleanly.
	if _, err := svc.SignInInApp("us"); err == nil || !strings.Contains(strings.ToLower(err.Error()), "already open") {
		t.Fatalf("expected already open error, got %v", err)
	}

	if err := svc.CancelLogin(); err != nil {
		t.Fatalf("CancelLogin returned error: %v", err)
	}
	select {
	case err := <-errCh:
		if err == nil || !strings.Contains(strings.ToLower(err.Error()), "cancel") {
			t.Fatalf("expected cancellation error, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("CancelLogin did not unblock SignInInApp")
	}

	// Unsupported error propagates cleanly.
	svc.openAuthWin = func(context.Context, authWindowConfig) (string, error) {
		return "", errAuthWindowUnsupported
	}
	if _, err := svc.SignInInApp("uk"); !errors.Is(err, errAuthWindowUnsupported) {
		t.Fatalf("expected errAuthWindowUnsupported, got %v", err)
	}
}

func TestResetBooksClearsStagingAndPreservesLibraryOutput(t *testing.T) {
	svc := newTestService(t)

	if err := svc.db.UpsertBooks([]audible.LibraryItem{{
		ASIN:                "B000RESET1",
		Title:               "Resettable Book",
		Authors:             []audible.Name{{Name: "Fyodor Dostoyevsky"}},
		ContentDeliveryType: "MultiPartBook",
		ContentType:         "Product",
	}}); err != nil {
		t.Fatal(err)
	}

	bookWork := filepath.Join(svc.cfg.WorkDir, "B000RESET1")
	if err := os.MkdirAll(bookWork, 0o755); err != nil {
		t.Fatal(err)
	}
	stagedSrc := filepath.Join(bookWork, "B000RESET1.aaxc")
	if err := os.WriteFile(stagedSrc, []byte("staged"), 0o644); err != nil {
		t.Fatal(err)
	}
	libOut := filepath.Join(svc.cfg.LibraryDir, "Fyodor Dostoyevsky", "Resettable Book", "Resettable Book.m4b")
	if err := os.MkdirAll(filepath.Dir(libOut), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(libOut, []byte("existing-library-m4b"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := svc.db.UpdateBookDownloaded("B000RESET1", stagedSrc, "", "", "aaxc"); err != nil {
		t.Fatal(err)
	}
	if err := svc.db.UpdateBookMoved("B000RESET1", libOut, 1234, 600, 10, true, "aaxc", false); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.ResetBooks([]string{"../evil"}); err == nil {
		t.Fatal("expected ResetBooks to reject invalid ASIN")
	}

	svc.mu.Lock()
	svc.running = true
	svc.mu.Unlock()
	if _, err := svc.ResetBooks([]string{"B000RESET1"}); err == nil {
		t.Fatal("expected ResetBooks to refuse while running")
	}
	svc.mu.Lock()
	svc.running = false
	svc.mu.Unlock()

	count, err := svc.ResetBooks([]string{"B000RESET1", "B000RESET1"})
	if err != nil {
		t.Fatalf("ResetBooks: %v", err)
	}
	if count != 1 {
		t.Fatalf("count = %d, want 1", count)
	}
	if _, err := os.Stat(bookWork); !os.IsNotExist(err) {
		t.Fatalf("staging folder %s still exists after ResetBooks", bookWork)
	}
	if got, err := os.ReadFile(libOut); err != nil || string(got) != "existing-library-m4b" {
		t.Fatalf("library file was modified during ResetBooks: err=%v data=%q", err, got)
	}
	b, err := svc.db.GetBook("B000RESET1")
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != store.StatusNew || b.OutputPath != "" {
		t.Fatalf("expected book reset to new with cleared outputPath, got %+v", b)
	}
}
