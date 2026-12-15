package pipeline

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"audiliberate/internal/audible"
	internalmp4 "audiliberate/internal/mp4"
	"audiliberate/internal/store"

	"github.com/Eyevinn/mp4ff/mp4"
)

func buildEncryptedTestAAXC(t *testing.T, path string, key, iv []byte) {
	t.Helper()
	buildTestAudioMP4(t, path, key, iv)
}

func buildPlainTestM4A(t *testing.T, path string) {
	t.Helper()
	buildTestAudioMP4(t, path, nil, nil)
}

func buildTestAudioMP4(t *testing.T, path string, key, iv []byte) {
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

	brand := "M4A "
	compat := []string{"M4A ", "mp42", "isom"}
	if len(key) > 0 {
		brand = "aaxc"
		compat = []string{"aaxc", "mp42", "isom"}
	}
	ftyp := mp4.NewFtyp(brand, 0, compat)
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
	if len(key) > 0 {
		block, err := aes.NewCipher(key)
		if err != nil {
			t.Fatal(err)
		}
		enc := make([]byte, sampleSize)
		for i := 0; i < samples; i++ {
			cipher.NewCBCEncrypter(block, iv).CryptBlocks(enc, plain)
			buf.Write(enc)
		}
	} else {
		for i := 0; i < samples; i++ {
			buf.Write(plain)
		}
	}

	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestStagedConvertAndMove(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	workDir := filepath.Join(dir, "work")
	destDir := filepath.Join(dir, "audiobooks")

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if err := st.UpsertBooks([]audible.LibraryItem{{
		ASIN:                "B000STAGE1",
		Title:               "The Stage Book",
		Authors:             []audible.Name{{Name: "Alice Writer"}},
		ContentDeliveryType: "SinglePartBook",
		ContentType:         "Product",
		RuntimeLengthMin:    0,
	}}); err != nil {
		t.Fatal(err)
	}

	p, err := New(Config{
		LibraryDir: destDir,
		WorkDir:    workDir,
		LocalOnly:  true,
		Store:      st,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Calling Convert before Download must return a clean error result without crashing.
	res, err := p.Convert(context.Background(), []string{"B000STAGE1"}, StageOptions{})
	if err != nil || len(res) != 1 || res[0].Status != StatusFailed {
		t.Fatalf("expected failed Convert before Download, got res=%+v err=%v", res, err)
	}

	// Stage a synthetic encrypted AAXC + voucher + cover as if Download completed.
	bookWork := filepath.Join(workDir, "B000STAGE1")
	if err := os.MkdirAll(bookWork, 0o755); err != nil {
		t.Fatal(err)
	}
	key := []byte("0123456789abcdef")
	iv := []byte("fedcba9876543210")
	srcPath := filepath.Join(bookWork, "B000STAGE1.aaxc")
	buildEncryptedTestAAXC(t, srcPath, key, iv)

	voucherPath := srcPath + ".voucher.json"
	vraw, _ := json.Marshal(voucherFile{
		Key: "30313233343536373839616263646566",
		IV:  "66656463626139383736353433323130",
	})
	if err := os.WriteFile(voucherPath, vraw, 0o600); err != nil {
		t.Fatal(err)
	}
	coverPath := filepath.Join(bookWork, "cover.jpg")
	if err := os.WriteFile(coverPath, []byte{0xff, 0xd8, 0xff, 0xd9}, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := st.UpdateBookDownloaded("B000STAGE1", srcPath, voucherPath, coverPath, "aaxc"); err != nil {
		t.Fatal(err)
	}

	// Stage 2: Convert.
	convRes, err := p.Convert(context.Background(), []string{"B000STAGE1"}, StageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(convRes) != 1 || convRes[0].Status != StatusDone {
		t.Fatalf("Convert failed: %+v", convRes)
	}
	b, err := st.GetBook("B000STAGE1")
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != store.StatusConverted || b.StagedM4BPath == "" || !b.HasCover {
		t.Fatalf("unexpected converted DB state: %+v", b)
	}
	if _, err := os.Stat(b.StagedM4BPath); err != nil {
		t.Fatalf("staged M4B missing: %v", err)
	}

	// Stage 3: Move into <destDir>/Alice Writer/The Stage Book/The Stage Book.m4b.
	var renameEvents [][2]int64
	moveRes, err := p.Move(context.Background(), []string{"B000STAGE1"}, destDir, StageOptions{
		OnByteProgress: func(_ string, _ string, written, total int64) {
			renameEvents = append(renameEvents, [2]int64{written, total})
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(renameEvents) < 2 || renameEvents[0][0] != 0 || renameEvents[len(renameEvents)-1][0] != renameEvents[0][1] {
		t.Fatalf("expected 0->total byte progress events on Move rename, got %v", renameEvents)
	}
	if len(moveRes) != 1 || moveRes[0].Status != StatusDone {
		t.Fatalf("Move failed: %+v", moveRes)
	}
	wantPath := filepath.Join(destDir, "Alice Writer", "The Stage Book", "The Stage Book.m4b")
	if moveRes[0].OutputPath != wantPath {
		t.Fatalf("OutputPath=%q, want %q", moveRes[0].OutputPath, wantPath)
	}
	if _, err := os.Stat(wantPath); err != nil {
		t.Fatalf("final M4B missing: %v", err)
	}
	b, _ = st.GetBook("B000STAGE1")
	if b.Status != store.StatusDone || b.OutputPath != wantPath || b.StagedM4BPath != "" {
		t.Fatalf("unexpected moved DB state: %+v", b)
	}
	if _, err := os.Stat(bookWork); !os.IsNotExist(err) {
		t.Fatalf("staging directory should be cleaned up after Move, err=%v", err)
	}
}

func TestPipelinePathSafetyAndFetchCoverValidation(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	workDir := filepath.Join(dir, "work")
	destDir := filepath.Join(dir, "audiobooks")
	outside := filepath.Join(dir, "outside.m4b")
	if err := os.WriteFile(outside, []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if err := st.UpsertBooks([]audible.LibraryItem{
		{ASIN: "../escape", Title: "Bad ASIN", Authors: []audible.Name{{Name: "A"}}},
		{ASIN: "B000OUT1", Title: "Escaped Stage", Authors: []audible.Name{{Name: "A"}}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateBookConverted("B000OUT1", outside, 7, 10, 1, false, "aaxc"); err != nil {
		t.Fatal(err)
	}

	p, err := New(Config{
		LibraryDir: destDir,
		WorkDir:    workDir,
		LocalOnly:  true,
		Store:      st,
	})
	if err != nil {
		t.Fatal(err)
	}

	// ASIN with path traversal must fail cleanly.
	if res, err := p.Convert(context.Background(), []string{"../escape"}, StageOptions{}); err != nil || len(res) != 1 || res[0].Status != StatusFailed {
		t.Fatalf("expected invalid ASIN failure, got res=%+v err=%v", res, err)
	}
	// StagedM4BPath outside WorkDir must fail cleanly.
	if res, err := p.Move(context.Background(), []string{"B000OUT1"}, destDir, StageOptions{}); err != nil || len(res) != 1 || res[0].Status != StatusFailed || !strings.Contains(res[0].Error, "escapes") {
		t.Fatalf("expected WorkDir escape rejection, got res=%+v err=%v", res, err)
	}

	// fetchCover checks: reject file://, non-HTTPS non-loopback, HTML payload; accept JPEG/PNG on loopback.
	if got := p.fetchCover(context.Background(), "file:///etc/passwd"); got != nil {
		t.Fatal("expected nil for file:// cover URL")
	}
	if got := p.fetchCover(context.Background(), "http://example.com/cover.jpg"); got != nil {
		t.Fatal("expected nil for plain http non-loopback URL")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/html":
			_, _ = w.Write([]byte("<html>not an image</html>"))
		case "/jpg":
			_, _ = w.Write([]byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10})
		case "/png":
			_, _ = w.Write([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\r"))
		}
	}))
	defer srv.Close()

	if got := p.fetchCover(context.Background(), srv.URL+"/html"); got != nil {
		t.Fatal("expected nil for non-image cover response")
	}
	if got := p.fetchCover(context.Background(), srv.URL+"/jpg"); got == nil || got.Type != 13 {
		t.Fatalf("expected JPEG cover Type 13, got %+v", got)
	}
	if got := p.fetchCover(context.Background(), srv.URL+"/png"); got == nil || got.Type != 14 {
		t.Fatalf("expected PNG cover Type 14, got %+v", got)
	}
}

func TestStagedMpegPassthroughChaptersAndPDF(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	workDir := filepath.Join(dir, "staging")
	destDir := filepath.Join(dir, "library")

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if err := st.UpsertBooks([]audible.LibraryItem{{
		ASIN:                "B000MPEG01",
		Title:               "Free Audio Book",
		Authors:             []audible.Name{{Name: "Bob Free"}},
		ContentDeliveryType: "SinglePartBook",
		ContentType:         "Product",
		RuntimeLengthMin:    0,
	}}); err != nil {
		t.Fatal(err)
	}

	p, err := New(Config{
		LibraryDir: destDir,
		WorkDir:    workDir,
		LocalOnly:  true,
		Store:      st,
	})
	if err != nil {
		t.Fatal(err)
	}

	bookWork := filepath.Join(workDir, "B000MPEG01")
	if err := os.MkdirAll(bookWork, 0o755); err != nil {
		t.Fatal(err)
	}
	srcPath := filepath.Join(bookWork, "B000MPEG01.m4a")
	buildPlainTestM4A(t, srcPath)

	chPath := filepath.Join(bookWork, "B000MPEG01.chapters.json")
	if err := writeChaptersFile(chPath, []audible.Chapter{
		{Title: "Opening", StartOffsetMs: 0, LengthMs: 110},
		{Title: "Ending", StartOffsetMs: 110, LengthMs: 120},
	}); err != nil {
		t.Fatal(err)
	}

	// Verify downloadPDF validation (rejects bad schemes and HTML; accepts %PDF- on loopback).
	if err := downloadPDF(context.Background(), "file:///etc/passwd", filepath.Join(bookWork, "bad.pdf")); err == nil {
		t.Fatal("expected file:// PDF URL rejection")
	}
	if err := downloadPDF(context.Background(), "http://example.com/guide.pdf", filepath.Join(bookWork, "bad2.pdf")); err == nil {
		t.Fatal("expected non-loopback http:// PDF URL rejection")
	}
	pdfBytes := []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\ntrailer\n<<>>\n%%EOF\n")
	pdfSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/html" {
			_, _ = w.Write([]byte("<html>nope</html>"))
			return
		}
		_, _ = w.Write(pdfBytes)
	}))
	defer pdfSrv.Close()

	if err := downloadPDF(context.Background(), pdfSrv.URL+"/html", filepath.Join(bookWork, "bad3.pdf")); err == nil {
		t.Fatal("expected HTML payload rejection by downloadPDF")
	}
	pdfPath := filepath.Join(bookWork, "B000MPEG01.pdf")
	if err := downloadPDF(context.Background(), pdfSrv.URL+"/guide.pdf", pdfPath); err != nil {
		t.Fatalf("downloadPDF failed: %v", err)
	}

	if err := st.UpdateBookDownloaded("B000MPEG01", srcPath, "", "", "mpeg"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateBookStagedExtras("B000MPEG01", chPath, pdfPath); err != nil {
		t.Fatal(err)
	}

	convRes, err := p.Convert(context.Background(), []string{"B000MPEG01"}, StageOptions{})
	if err != nil || len(convRes) != 1 || convRes[0].Status != StatusDone {
		t.Fatalf("Convert failed: res=%+v err=%v", convRes, err)
	}
	b, err := st.GetBook("B000MPEG01")
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != store.StatusConverted || b.Mode != "mpeg" || b.Chapters != 2 {
		t.Fatalf("unexpected converted book state: %+v", b)
	}
	info, err := internalmp4.ReadInfo(b.StagedM4BPath)
	if err != nil {
		t.Fatalf("ReadInfo on converted mpeg m4b: %v", err)
	}
	if info.Chapters != 2 || info.Samples != 10 {
		t.Fatalf("unexpected M4B info: %+v", info)
	}

	moveRes, err := p.Move(context.Background(), []string{"B000MPEG01"}, destDir, StageOptions{})
	if err != nil || len(moveRes) != 1 || moveRes[0].Status != StatusDone {
		t.Fatalf("Move failed: res=%+v err=%v", moveRes, err)
	}
	wantPDF := filepath.Join(destDir, "Bob Free", "Free Audio Book", "Free Audio Book.pdf")
	gotPDF, err := os.ReadFile(wantPDF)
	if err != nil {
		t.Fatalf("companion PDF not moved to %s: %v", wantPDF, err)
	}
	if !bytes.Equal(gotPDF, pdfBytes) {
		t.Fatalf("moved PDF content mismatch")
	}
	b, _ = st.GetBook("B000MPEG01")
	if !b.HasPDF || b.OutputPDFPath != wantPDF || b.StagedPDFPath != "" {
		t.Fatalf("unexpected DB PDF state after move: %+v", b)
	}
}

func TestMoveReportsByteProgressAndSupportsCancel(t *testing.T) {
	origRename := moveRenameFile
	t.Cleanup(func() { moveRenameFile = origRename })
	moveRenameFile = func(_, _ string) error {
		return errors.New("simulated cross-device link")
	}

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	workDir := filepath.Join(dir, "work")
	destDir := filepath.Join(dir, "audiobooks")

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if err := st.UpsertBooks([]audible.LibraryItem{
		{
			ASIN:                "B000MOVE01",
			Title:               "Chunked Copy Book",
			Authors:             []audible.Name{{Name: "Carol Copier"}},
			ContentDeliveryType: "SinglePartBook",
			ContentType:         "Product",
		},
		{
			ASIN:                "B000MOVE02",
			Title:               "Cancelled Copy Book",
			Authors:             []audible.Name{{Name: "Dan Canceller"}},
			ContentDeliveryType: "SinglePartBook",
			ContentType:         "Product",
		},
	}); err != nil {
		t.Fatal(err)
	}

	p, err := New(Config{
		LibraryDir: destDir,
		WorkDir:    workDir,
		LocalOnly:  true,
		Store:      st,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Book 1: ~2 MiB M4B + 128 KiB companion PDF across simulated cross-FS boundary.
	w1 := filepath.Join(workDir, "B000MOVE01")
	if err := os.MkdirAll(w1, 0o755); err != nil {
		t.Fatal(err)
	}
	m4bData := bytes.Repeat([]byte("M4B-FRAME-DATA--"), 128*1024) // 2 MiB
	pdfData := bytes.Repeat([]byte("PDF-PAGE"), 16*1024)          // 128 KiB
	m4b1 := filepath.Join(w1, "B000MOVE01.m4b")
	pdf1 := filepath.Join(w1, "B000MOVE01.pdf")
	if err := os.WriteFile(m4b1, m4bData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pdf1, pdfData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateBookConverted("B000MOVE01", m4b1, int64(len(m4bData)), 1200, 10, true, "aaxc"); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateBookStagedExtras("B000MOVE01", "", pdf1); err != nil {
		t.Fatal(err)
	}

	wantTotal := int64(len(m4bData) + len(pdfData))
	var events [][2]int64
	res, err := p.Move(context.Background(), []string{"B000MOVE01"}, destDir, StageOptions{
		OnByteProgress: func(_ string, _ string, written, total int64) {
			events = append(events, [2]int64{written, total})
		},
	})
	if err != nil || len(res) != 1 || res[0].Status != StatusDone {
		t.Fatalf("cross-FS Move failed: res=%+v err=%v", res, err)
	}
	if len(events) < 3 {
		t.Fatalf("expected >= 3 byte progress updates (0, intermediate, final), got %v", events)
	}
	if events[0][0] != 0 || events[0][1] != wantTotal {
		t.Fatalf("first event=%v, want [0 %d]", events[0], wantTotal)
	}
	if events[len(events)-1][0] != wantTotal || events[len(events)-1][1] != wantTotal {
		t.Fatalf("final event=%v, want [%d %d]", events[len(events)-1], wantTotal, wantTotal)
	}
	sawMid := false
	var prev int64 = -1
	for _, ev := range events {
		if ev[1] != wantTotal {
			t.Fatalf("inconsistent total in event %v, want %d", ev, wantTotal)
		}
		if ev[0] < prev {
			t.Fatalf("non-monotonic progress: %d after %d", ev[0], prev)
		}
		if ev[0] > 0 && ev[0] < wantTotal {
			sawMid = true
		}
		prev = ev[0]
	}
	if !sawMid {
		t.Fatalf("expected intermediate chunk progress between 0 and %d, got %v", wantTotal, events)
	}
	if _, err := os.Stat(w1); !os.IsNotExist(err) {
		t.Fatalf("staging dir %s should be removed after Move", w1)
	}

	// Book 2: Cancel mid-copy via context; verify temp cleanup and status='converted' preserved.
	w2 := filepath.Join(workDir, "B000MOVE02")
	if err := os.MkdirAll(w2, 0o755); err != nil {
		t.Fatal(err)
	}
	bigData := bytes.Repeat([]byte("CANCEL-CHUNK-123"), 128*1024) // 2 MiB
	m4b2 := filepath.Join(w2, "B000MOVE02.m4b")
	if err := os.WriteFile(m4b2, bigData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateBookConverted("B000MOVE02", m4b2, int64(len(bigData)), 900, 5, false, "aaxc"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	_, merr := p.Move(ctx, []string{"B000MOVE02"}, destDir, StageOptions{
		OnByteProgress: func(_ string, _ string, written, total int64) {
			if written > 0 && written < total {
				cancel()
			}
		},
	})
	if !errors.Is(merr, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", merr)
	}
	bookDir2 := filepath.Join(destDir, "Dan Canceller", "Cancelled Copy Book")
	if entries, rerr := os.ReadDir(bookDir2); rerr == nil {
		for _, e := range entries {
			t.Fatalf("unexpected leftover file after cancelled Move: %s", e.Name())
		}
	}
	if _, err := os.Stat(m4b2); err != nil {
		t.Fatalf("staged M4B should remain after cancelled Move: %v", err)
	}
	b2, _ := st.GetBook("B000MOVE02")
	if b2.Status != store.StatusConverted {
		t.Fatalf("cancelled Move book status=%q, want converted", b2.Status)
	}
}

func TestMoveOverwriteReplacesExistingFile(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	workDir := filepath.Join(dir, "work")
	destDir := filepath.Join(dir, "audiobooks")

	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if err := st.UpsertBooks([]audible.LibraryItem{{
		ASIN:                "B000OVER01",
		Title:               "Replaced Book",
		Authors:             []audible.Name{{Name: "Eve Author"}},
		ContentDeliveryType: "SinglePartBook",
		ContentType:         "Product",
	}}); err != nil {
		t.Fatal(err)
	}

	destPath := filepath.Join(destDir, "Eve Author", "Replaced Book", "Replaced Book.m4b")
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(destPath, []byte("old-broken-m4b"), 0o644); err != nil {
		t.Fatal(err)
	}

	bookWork := filepath.Join(workDir, "B000OVER01")
	if err := os.MkdirAll(bookWork, 0o755); err != nil {
		t.Fatal(err)
	}
	stagedM4B := filepath.Join(bookWork, "B000OVER01.m4b")
	newData := []byte("fresh-fixed-m4b-payload")
	if err := os.WriteFile(stagedM4B, newData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateBookConverted("B000OVER01", stagedM4B, int64(len(newData)), 120, 3, false, "aaxc"); err != nil {
		t.Fatal(err)
	}

	// Overwrite: false skips existing file.
	pSkip, err := New(Config{
		LibraryDir: destDir,
		WorkDir:    workDir,
		Overwrite:  false,
		LocalOnly:  true,
		Store:      st,
	})
	if err != nil {
		t.Fatal(err)
	}
	resSkip, err := pSkip.Move(context.Background(), []string{"B000OVER01"}, destDir, StageOptions{})
	if err != nil || len(resSkip) != 1 || resSkip[0].Status != StatusSkipped {
		t.Fatalf("expected skip when Overwrite=false, got res=%+v err=%v", resSkip, err)
	}
	if got, _ := os.ReadFile(destPath); string(got) != "old-broken-m4b" {
		t.Fatalf("existing file unexpectedly modified when Overwrite=false: %q", got)
	}

	// Overwrite: true atomically replaces existing file.
	pOver, err := New(Config{
		LibraryDir: destDir,
		WorkDir:    workDir,
		Overwrite:  true,
		LocalOnly:  true,
		Store:      st,
	})
	if err != nil {
		t.Fatal(err)
	}
	resOver, err := pOver.Move(context.Background(), []string{"B000OVER01"}, destDir, StageOptions{})
	if err != nil || len(resOver) != 1 || resOver[0].Status != StatusDone {
		t.Fatalf("expected done when Overwrite=true, got res=%+v err=%v", resOver, err)
	}
	if got, _ := os.ReadFile(destPath); string(got) != string(newData) {
		t.Fatalf("expected replaced content %q, got %q", newData, got)
	}
}
