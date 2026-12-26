package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"audiliberate/internal/audible"
	"audiliberate/internal/store"

	"github.com/Eyevinn/mp4ff/mp4"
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

func waitForStageDone(t *testing.T, svc *AppService, run func() error) StageSummary {
	t.Helper()
	ch := make(chan StageSummary, 1)
	svc.onStageDone = func(sum StageSummary) {
		ch <- sum
	}
	if err := run(); err != nil {
		t.Fatalf("stage start failed: %v", err)
	}
	select {
	case sum := <-ch:
		return sum
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for stage:done")
		return StageSummary{}
	}
}

func buildTestEncryptedAAXC(t *testing.T, path string, key, iv []byte) {
	t.Helper()

	const audioTimescale = 44100
	const samples = 10
	const sampleSize = 32
	const sampleDelta = 1024

	audioDuration := uint64(samples * sampleDelta)
	audioMS := audioDuration * 1000 / audioTimescale

	audioStsd := mp4.NewStsdBox()
	audioStsd.AddChild(mp4.CreateAudioSampleEntryBox("mp4a", 2, 16, audioTimescale, mp4.CreateEsdsBox([]byte{0x12, 0x10})))
	sizes := make([]uint32, samples)
	for i := range sizes {
		sizes[i] = sampleSize
	}
	stsc := &mp4.StscBox{}
	if err := stsc.AddEntry(1, samples, 1); err != nil {
		t.Fatal(err)
	}
	co64 := &mp4.Co64Box{ChunkOffset: []uint64{0}}
	stbl := mp4.NewStblBox()
	stbl.AddChild(audioStsd)
	stbl.AddChild(&mp4.SttsBox{SampleCount: []uint32{samples}, SampleTimeDelta: []uint32{sampleDelta}})
	stbl.AddChild(stsc)
	stbl.AddChild(&mp4.StszBox{SampleNumber: samples, SampleSize: sizes})
	stbl.AddChild(co64)
	minf := mp4.NewMinfBox()
	minf.AddChild(&mp4.SmhdBox{})
	minf.AddChild(&mp4.DinfBox{Dref: mp4.CreateDref()})
	minf.AddChild(stbl)
	mdia := mp4.NewMdiaBox()
	mdia.AddChild(&mp4.MdhdBox{Version: 0, Timescale: audioTimescale, Duration: audioDuration})
	mdia.AddChild(&mp4.HdlrBox{HandlerType: "soun", Name: "SoundHandler"})
	mdia.AddChild(minf)
	trak := mp4.NewTrakBox()
	trak.AddChild(&mp4.TkhdBox{Version: 0, Flags: 3, TrackID: 1, Duration: audioMS, Volume: mp4.Fixed16(0x0100)})
	trak.AddChild(mdia)

	moov := mp4.NewMoovBox()
	moov.AddChild(&mp4.MvhdBox{
		Version:     0,
		Timescale:   1000,
		Duration:    audioMS,
		NextTrackID: 2,
		Rate:        mp4.Fixed32(0x00010000),
		Volume:      mp4.Fixed16(0x0100),
	})
	moov.AddChild(trak)

	ftyp := mp4.NewFtyp("aaxc", 0, []string{"aaxc", "mp42", "isom"})
	mdat := &mp4.MdatBox{}
	mdat.SetLazyDataSize(samples * sampleSize)
	co64.ChunkOffset[0] = ftyp.Size() + moov.Size() + mdat.HeaderSize()

	var buf bytes.Buffer
	if err := ftyp.Encode(&buf); err != nil {
		t.Fatal(err)
	}
	if err := moov.Encode(&buf); err != nil {
		t.Fatal(err)
	}
	if err := mdat.Encode(&buf); err != nil {
		t.Fatal(err)
	}

	plain := bytes.Repeat([]byte{0x42}, sampleSize)
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	enc := make([]byte, sampleSize)
	for i := 0; i < samples; i++ {
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(enc, plain)
		buf.Write(enc)
	}

	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDownloadAndConvertBooksAuthGuard(t *testing.T) {
	svc := newTestService(t)
	if err := svc.db.UpsertBooks([]audible.LibraryItem{{
		ASIN:                "B000NEW001",
		Title:               "Needs Download",
		Authors:             []audible.Name{{Name: "Test Author"}},
		ContentDeliveryType: "SinglePartBook",
		ContentType:         "Product",
	}}); err != nil {
		t.Fatal(err)
	}

	err := svc.DownloadAndConvertBooks([]string{"B000NEW001"})
	if err == nil || !strings.Contains(err.Error(), "sign in") {
		t.Fatalf("DownloadAndConvertBooks err=%v, want sign in error", err)
	}
	if svc.IsRunning() {
		t.Fatal("expected IsRunning=false after synchronous auth guard")
	}
}

func TestDownloadAndConvertBooksDownloadFailureNotifiesUser(t *testing.T) {
	svc := newTestService(t)
	if err := svc.db.UpsertBooks([]audible.LibraryItem{{
		ASIN:                "B000DLFAIL",
		Title:               "Broken Download Book",
		Authors:             []audible.Name{{Name: "Test Author"}},
		ContentDeliveryType: "SinglePartBook",
		ContentType:         "Product",
	}}); err != nil {
		t.Fatal(err)
	}

	// Point WorkDir at an existing regular file so p.Download fails deterministically
	// offline during directory creation without hitting Audible's servers.
	blockedWork := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blockedWork, []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.auth = &audible.Auth{Domain: "com"}
	svc.cfg.WorkDir = blockedWork
	svc.mu.Unlock()

	sum := waitForStageDone(t, svc, func() error {
		return svc.DownloadAndConvertBooks([]string{"B000DLFAIL"})
	})
	if sum.Stage != "download_convert" || sum.Failed != 1 || sum.Done != 0 {
		t.Fatalf("summary=%+v, want stage=download_convert failed=1 done=0", sum)
	}
	if !strings.Contains(sum.Error, "Download failed") || !strings.Contains(sum.Error, "Broken Download Book") {
		t.Fatalf("sum.Error=%q, want Download failed mentioning book title", sum.Error)
	}
	if st := svc.State(); st.LastError != sum.Error {
		t.Fatalf("State().LastError=%q, want %q", st.LastError, sum.Error)
	}
	b, err := svc.db.GetBook("B000DLFAIL")
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != store.StatusFailed || !strings.Contains(b.Error, "download failed:") {
		t.Fatalf("book=%+v, want status=failed and 'download failed:' error", b)
	}
}

func TestDownloadAndConvertBooksAlreadyDownloadedConvertFailureNotifiesUser(t *testing.T) {
	svc := newTestService(t)
	if err := svc.db.UpsertBooks([]audible.LibraryItem{{
		ASIN:                "B000CVFAIL",
		Title:               "Corrupt Audio Book",
		Authors:             []audible.Name{{Name: "Test Author"}},
		ContentDeliveryType: "SinglePartBook",
		ContentType:         "Product",
	}}); err != nil {
		t.Fatal(err)
	}
	bookWork := filepath.Join(svc.cfg.WorkDir, "B000CVFAIL")
	if err := os.MkdirAll(bookWork, 0o755); err != nil {
		t.Fatal(err)
	}
	badSrc := filepath.Join(bookWork, "B000CVFAIL.aaxc")
	if err := os.WriteFile(badSrc, []byte("not-a-valid-mp4"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := svc.db.UpdateBookDownloaded("B000CVFAIL", badSrc, "", "", "aaxc"); err != nil {
		t.Fatal(err)
	}

	// auth is nil: already-downloaded book skips download and fails cleanly in convert.
	sum := waitForStageDone(t, svc, func() error {
		return svc.DownloadAndConvertBooks([]string{"B000CVFAIL"})
	})
	if sum.Stage != "download_convert" || sum.Failed != 1 || sum.Done != 0 {
		t.Fatalf("summary=%+v, want stage=download_convert failed=1 done=0", sum)
	}
	if !strings.Contains(sum.Error, "Convert failed") || !strings.Contains(sum.Error, "Corrupt Audio Book") {
		t.Fatalf("sum.Error=%q, want Convert failed mentioning book title", sum.Error)
	}
	if st := svc.State(); st.LastError != sum.Error {
		t.Fatalf("State().LastError=%q, want %q", st.LastError, sum.Error)
	}
	b, err := svc.db.GetBook("B000CVFAIL")
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != store.StatusFailed || !strings.Contains(b.Error, "convert failed:") {
		t.Fatalf("book=%+v, want status=failed with 'convert failed:' error", b)
	}
	if b.StagedSourcePath != badSrc {
		t.Fatalf("StagedSourcePath=%q, want preserved %q", b.StagedSourcePath, badSrc)
	}
}

func TestDownloadAndConvertBooksAlreadyDownloadedConvertsAndContinuesPastFailure(t *testing.T) {
	svc := newTestService(t)
	if err := svc.db.UpsertBooks([]audible.LibraryItem{
		{
			ASIN:                "B000CVFAIL2",
			Title:               "Broken Convert Book",
			Authors:             []audible.Name{{Name: "Alice Author"}},
			ContentDeliveryType: "SinglePartBook",
			ContentType:         "Product",
		},
		{
			ASIN:                "B000GOOD01",
			Title:               "Working Convert Book",
			Authors:             []audible.Name{{Name: "Bob Author"}},
			ContentDeliveryType: "SinglePartBook",
			ContentType:         "Product",
		},
	}); err != nil {
		t.Fatal(err)
	}

	badWork := filepath.Join(svc.cfg.WorkDir, "B000CVFAIL2")
	if err := os.MkdirAll(badWork, 0o755); err != nil {
		t.Fatal(err)
	}
	badSrc := filepath.Join(badWork, "B000CVFAIL2.aaxc")
	if err := os.WriteFile(badSrc, []byte("corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := svc.db.UpdateBookDownloaded("B000CVFAIL2", badSrc, "", "", "aaxc"); err != nil {
		t.Fatal(err)
	}

	goodWork := filepath.Join(svc.cfg.WorkDir, "B000GOOD01")
	if err := os.MkdirAll(goodWork, 0o755); err != nil {
		t.Fatal(err)
	}
	key := []byte("0123456789abcdef")
	iv := []byte("fedcba9876543210")
	goodSrc := filepath.Join(goodWork, "B000GOOD01.aaxc")
	buildTestEncryptedAAXC(t, goodSrc, key, iv)
	voucherPath := goodSrc + ".voucher.json"
	voucherJSON := `{"key":"30313233343536373839616263646566","iv":"66656463626139383736353433323130"}`
	if err := os.WriteFile(voucherPath, []byte(voucherJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := svc.db.UpdateBookDownloaded("B000GOOD01", goodSrc, voucherPath, "", "aaxc"); err != nil {
		t.Fatal(err)
	}

	sum := waitForStageDone(t, svc, func() error {
		return svc.DownloadAndConvertBooks([]string{"B000CVFAIL2", "B000GOOD01"})
	})
	if sum.Stage != "download_convert" || sum.Done != 1 || sum.Failed != 1 {
		t.Fatalf("summary=%+v, want stage=download_convert done=1 failed=1", sum)
	}
	if !strings.Contains(sum.Error, "Convert failed") || !strings.Contains(sum.Error, "Broken Convert Book") {
		t.Fatalf("sum.Error=%q, want Convert failed mentioning Broken Convert Book", sum.Error)
	}

	badBook, err := svc.db.GetBook("B000CVFAIL2")
	if err != nil {
		t.Fatal(err)
	}
	if badBook.Status != store.StatusFailed {
		t.Fatalf("badBook.Status=%q, want failed", badBook.Status)
	}

	goodBook, err := svc.db.GetBook("B000GOOD01")
	if err != nil {
		t.Fatal(err)
	}
	if goodBook.Status != store.StatusConverted || goodBook.StagedM4BPath == "" {
		t.Fatalf("goodBook=%+v, want status=converted with staged M4B", goodBook)
	}
	fi, err := os.Stat(goodBook.StagedM4BPath)
	if err != nil || fi.Size() == 0 {
		t.Fatalf("staged M4B missing or empty (%s): err=%v", goodBook.StagedM4BPath, err)
	}
}
