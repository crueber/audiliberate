// Package pipeline implements discover → license → download → decrypt →
// verify → merge (multipart) → move, with SQLite-backed book state.
package pipeline

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"audiliberate/internal/audible"
	"audiliberate/internal/decrypt"
	"audiliberate/internal/merge"
	"audiliberate/internal/mp4"
	"audiliberate/internal/store"
)

// Config is the pipeline configuration.
type Config struct {
	AuthFile    string
	LibraryDir  string
	WorkDir     string
	StatePath   string
	Marketplace string
	Prefer      string // best | aaxc | aax
	Naming      string
	Overwrite   bool
	KeepSource  bool
	// ForceParts skips the whole-book parent AAXC attempt for multipart books
	// and always downloads and merges the child AudioParts. It exists for
	// diagnostics and tests; there is intentionally no CLI flag for it.
	ForceParts bool
	// LocalOnly skips requiring Audible auth when constructing a Pipeline for
	// offline Convert (AAXC) or Move operations.
	LocalOnly bool
	Store     *store.Store
	Auth      *audible.Auth
}

// DefaultConfig returns sensible per-user paths.
func DefaultConfig() Config {
	home, _ := os.UserHomeDir()
	cache, _ := os.UserCacheDir()
	if cache == "" {
		cache = filepath.Join(home, ".cache")
	}
	return Config{
		AuthFile:   filepath.Join(home, ".audible", "audible.json"),
		LibraryDir: filepath.Join(home, "Audiobooks"),
		WorkDir:    filepath.Join(cache, "audiliberate", "work"),
		StatePath:  filepath.Join(cache, "audiliberate", "state.json"),
		Prefer:     "best",
	}
}

// RunOptions controls a run.
type RunOptions struct {
	ASINs    []string
	All      bool
	Since    string
	DryRun   bool
	FailFast bool
	Progress func(current, total int, title string)
}

// Pipeline ties the client, DB, state, and media engine together.
type Pipeline struct {
	Cfg    Config
	Auth   *audible.Auth
	Client *audible.Client
	State  *State
	Logf   func(format string, args ...any)
}

// New loads auth and state.
func New(cfg Config) (*Pipeline, error) {
	if cfg.LibraryDir == "" || cfg.WorkDir == "" {
		return nil, fmt.Errorf("pipeline: library dir and work dir are required")
	}
	if cfg.Prefer == "" {
		cfg.Prefer = "best"
	}
	if cfg.StatePath == "" {
		cfg.StatePath = filepath.Join(cfg.WorkDir, "state.json")
	}
	auth := cfg.Auth
	var err error
	if auth == nil && cfg.Store != nil {
		auth, err = cfg.Store.Auth()
		if err != nil && !cfg.LocalOnly {
			return nil, err
		}
	}
	if auth == nil && !cfg.LocalOnly {
		if cfg.AuthFile == "" {
			return nil, fmt.Errorf("pipeline: no auth source")
		}
		auth, err = audible.LoadAuth(cfg.AuthFile, cfg.Marketplace)
		if err != nil {
			return nil, err
		}
	}
	if auth != nil && cfg.Store != nil && auth.OnChange == nil {
		mp := cfg.Marketplace
		auth.OnChange = func(updated audible.AuthFile) {
			_ = cfg.Store.SaveAuth(&updated, mp)
		}
	}
	st, err := LoadState(cfg.StatePath)
	if err != nil {
		return nil, err
	}
	var client *audible.Client
	if auth != nil {
		client = audible.New(auth)
	}
	return &Pipeline{
		Cfg:    cfg,
		Auth:   auth,
		Client: client,
		State:  st,
		Logf:   log.Printf,
	}, nil
}

type target struct {
	item  *audible.LibraryItem
	parts []audible.LibraryItem
}

// Run executes the pipeline.
func (p *Pipeline) Run(ctx context.Context, opts RunOptions) ([]*BookState, error) {
	targets, err := p.buildTargets(ctx, opts)
	if err != nil {
		return nil, err
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("pipeline: no matching books (use -asin or -all)")
	}

	var results []*BookState
	for i, t := range targets {
		title := targetTitle(t)
		if opts.Progress != nil {
			opts.Progress(i+1, len(targets), title)
		}
		p.Logf("[%d/%d] %s", i+1, len(targets), title)
		st := p.process(ctx, t, opts)
		results = append(results, st)
		p.State.Set(st)
		if err := p.State.Save(p.Cfg.StatePath); err != nil {
			return results, err
		}
		switch st.Status {
		case StatusDone:
			p.Logf("  done: %s (%s, %.1f min, %d chapters, cover=%v)", st.Path, st.Mode, st.Duration/60, st.Chapters, st.HasCover)
		case StatusSkipped:
			p.Logf("  skipped: %s", st.Path)
		case StatusFailed:
			p.Logf("  FAILED: %s", st.Error)
			if opts.FailFast {
				return results, fmt.Errorf("%s: %s", st.ASIN, st.Error)
			}
		}
	}
	p.State.LastRun = time.Now().UTC()
	_ = p.State.Save(p.Cfg.StatePath)
	return results, nil
}

func (p *Pipeline) buildTargets(ctx context.Context, opts RunOptions) ([]target, error) {
	if opts.Since != "" {
		if _, err := parseSinceCutoff(opts.Since); err != nil {
			return nil, err
		}
	}
	if p.Cfg.Store != nil {
		books, err := p.Cfg.Store.ListBooks()
		if err != nil {
			return nil, err
		}
		if len(books) == 0 {
			if _, err := p.Cfg.Store.Sync(ctx, p.Client, true); err != nil {
				return nil, err
			}
			books, err = p.Cfg.Store.ListBooks()
			if err != nil {
				return nil, err
			}
		}
		var targets []target
		requested := map[string]bool{}
		for _, a := range opts.ASINs {
			requested[a] = true
		}
		for _, b := range books {
			if len(requested) > 0 && !requested[b.ASIN] {
				continue
			}
			if len(requested) == 0 {
				if !opts.All && opts.Since == "" {
					continue
				}
				if opts.Since != "" && !bookAddedSince(b, opts.Since) {
					continue
				}
			}
			if b.ContentType == "Podcast" || b.DeliveryType == "PodcastParent" {
				continue
			}
			item := b.ToItem()
			t := target{item: &item}
			if b.DeliveryType != "MultiPartBook" {
				t.parts = []audible.LibraryItem{item}
			}
			targets = append(targets, t)
		}
		if len(requested) > 0 && len(targets) == 0 {
			return nil, fmt.Errorf("pipeline: requested ASIN not found in database")
		}
		return targets, nil
	}

	items, err := p.Client.FullLibrary(ctx, 1000)
	if err != nil {
		return nil, err
	}
	var targets []target
	if len(opts.ASINs) > 0 {
		for _, asin := range opts.ASINs {
			asin = strings.TrimSpace(asin)
			if asin == "" {
				continue
			}
			found := false
			for i := range items {
				if items[i].ASIN == asin {
					t, err := p.expand(ctx, &items[i])
					if err != nil {
						return nil, err
					}
					targets = append(targets, t...)
					found = true
					break
				}
			}
			if !found {
				return nil, fmt.Errorf("pipeline: ASIN %s not found in library", asin)
			}
		}
	} else {
		for i := range items {
			it := &items[i]
			if it.ContentType == "Podcast" || it.ContentDeliveryType == "PodcastParent" {
				continue
			}
			if !opts.All && opts.Since == "" {
				continue
			}
			if opts.Since != "" && !addedSince(it, opts.Since) {
				continue
			}
			t, err := p.expand(ctx, it)
			if err != nil {
				return nil, err
			}
			targets = append(targets, t...)
		}
	}
	return targets, nil
}

func (p *Pipeline) partItems(ctx context.Context, parentASIN string) ([]audible.LibraryItem, error) {
	if p.Cfg.Store != nil {
		items, err := p.Cfg.Store.PartItems(parentASIN)
		if err == nil && len(items) > 0 {
			hasCodecs := false
			for _, it := range items {
				if len(it.AvailableCodecs) > 0 {
					hasCodecs = true
					break
				}
			}
			if hasCodecs {
				return items, nil
			}
		}
		children, err := p.Cfg.Store.SyncParts(ctx, p.Client, parentASIN)
		if err != nil {
			return nil, err
		}
		return children, nil
	}
	return p.Client.Children(ctx, parentASIN, 1000)
}

func (p *Pipeline) expand(ctx context.Context, parent *audible.LibraryItem) ([]target, error) {
	parts := []audible.LibraryItem{*parent}
	if parent.ContentDeliveryType == "MultiPartBook" {
		children, err := p.partItems(ctx, parent.ASIN)
		if err != nil {
			return nil, err
		}
		if len(children) > 0 {
			parts = children
		}
	}
	return []target{{item: parent, parts: parts}}, nil
}

func (p *Pipeline) process(ctx context.Context, t target, opts RunOptions) *BookState {
	st := &BookState{
		ASIN:       t.item.ASIN,
		ParentASIN: t.item.ASIN,
		Title:      targetTitle(t),
	}
	final, err := p.outputPath(t)
	if err != nil {
		st.Status = StatusFailed
		st.Error = err.Error()
		return st
	}
	st.Path = final

	if !p.Cfg.Overwrite {
		if fi, err := os.Stat(final); err == nil && fi.Size() > 0 {
			st.Status = StatusSkipped
			return st
		}
	}
	if opts.DryRun {
		p.Logf("  would write %s (%d part(s))", final, len(t.parts))
		st.Status = StatusSkipped
		return st
	}

	if !store.ValidASIN(t.item.ASIN) {
		st.Status = StatusFailed
		st.Error = fmt.Sprintf("invalid ASIN %q", t.item.ASIN)
		return st
	}
	workDir := filepath.Join(p.Cfg.WorkDir, t.item.ASIN)
	if err := strictSubpathSafe(p.Cfg.WorkDir, workDir); err != nil {
		st.Status = StatusFailed
		st.Error = err.Error()
		return st
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		st.Status = StatusFailed
		st.Error = err.Error()
		return st
	}

	if t.item.ContentDeliveryType == "MultiPartBook" {
		// Audible now issues a whole-book AAXC for the parent ASIN. Try that
		// first; only expand and merge child parts if it fails.
		if p.Cfg.ForceParts {
			p.Logf("  forced parts mode: skipping whole-book parent AAXC")
		} else if done := p.tryParent(ctx, t, final, workDir, st); done != nil {
			return done
		}
		parts, err := p.partItems(ctx, t.item.ASIN)
		if err != nil {
			p.fail(st, t.item.ASIN, err)
			return st
		}
		if len(parts) == 0 {
			p.fail(st, t.item.ASIN, fmt.Errorf("no parts for multipart book"))
			return st
		}
		t.parts = parts
		return p.processMultipart(ctx, t, final, workDir, st)
	}
	if len(t.parts) == 0 {
		t.parts = []audible.LibraryItem{*t.item}
	}
	return p.processSingle(ctx, t, final, workDir, st)
}

// tryParent attempts a whole-book AAXC/AAX for a multipart parent. It returns
// nil when the caller should fall back to the child parts.
func (p *Pipeline) tryParent(ctx context.Context, t target, final, workDir string, st *BookState) *BookState {
	parentWork := filepath.Join(workDir, "parent")
	m4b, res, mode, err := p.fetchWithFallback(ctx, t.item, parentWork)
	if err != nil {
		p.Logf("  whole-book parent failed: %v; falling back to parts", err)
		return nil
	}
	if !durationOK(res.Duration, t.item.RuntimeLengthMin) {
		p.Logf("  whole-book parent is too short (%.1f min vs %d min); falling back to parts", res.Duration/60, t.item.RuntimeLengthMin)
		return nil
	}
	if strings.EqualFold(filepath.Ext(m4b), ".mp3") {
		final = strings.TrimSuffix(final, filepath.Ext(final)) + ".mp3"
		st.Path = final
	} else if tagged, mres, merr := p.finalizeM4B(ctx, t.item, m4b, parentWork); merr == nil {
		m4b = tagged
		res.OutputSize = mres.Bytes
		res.Duration = mres.Duration
		res.Chapters = mres.Chapters
		res.HasCover = mres.HasCover
	} else {
		p.Logf("  metadata rewrite failed (keeping decrypted file): %v", merr)
	}
	if err := atomicCopy(m4b, final); err != nil {
		p.fail(st, t.item.ASIN, err)
		return st
	}
	pdfFinal := p.copyCompanionPDF(ctx, t.item.PDFURL, final)
	st.Status = StatusDone
	st.Mode = string(mode)
	st.Bytes = res.OutputSize
	st.Duration = res.Duration
	st.Chapters = res.Chapters
	st.HasCover = res.HasCover
	if p.Cfg.Store != nil {
		_ = p.Cfg.Store.UpdateBookDone(t.item.ASIN, final, string(mode), res.OutputSize, res.Duration, res.Chapters, res.HasCover)
		if pdfFinal != "" {
			_ = p.Cfg.Store.UpdateBookPDFOutput(t.item.ASIN, pdfFinal)
		}
	}
	if !p.Cfg.KeepSource && strictSubpathSafe(p.Cfg.WorkDir, workDir) == nil {
		_ = os.RemoveAll(workDir)
	}
	return st
}

func (p *Pipeline) processSingle(ctx context.Context, t target, final, workDir string, st *BookState) *BookState {
	m4b, res, mode, err := p.fetchWithFallback(ctx, &t.parts[0], workDir)
	if err != nil {
		p.fail(st, t.item.ASIN, err)
		return st
	}
	if !durationOK(res.Duration, t.item.RuntimeLengthMin) {
		p.fail(st, t.item.ASIN, fmt.Errorf("decoded duration %.1f min is too short for %d min", res.Duration/60, t.item.RuntimeLengthMin))
		return st
	}
	if strings.EqualFold(filepath.Ext(m4b), ".mp3") {
		final = strings.TrimSuffix(final, filepath.Ext(final)) + ".mp3"
		st.Path = final
	} else if tagged, mres, merr := p.finalizeM4B(ctx, t.item, m4b, workDir); merr == nil {
		m4b = tagged
		res.OutputSize = mres.Bytes
		res.Duration = mres.Duration
		res.Chapters = mres.Chapters
		res.HasCover = mres.HasCover
	} else {
		p.Logf("  metadata rewrite failed (keeping decrypted file): %v", merr)
	}
	if err := atomicCopy(m4b, final); err != nil {
		p.fail(st, t.item.ASIN, err)
		return st
	}
	pdfURL := t.item.PDFURL
	if t.parts[0].PDFURL != "" {
		pdfURL = t.parts[0].PDFURL
	}
	pdfFinal := p.copyCompanionPDF(ctx, pdfURL, final)
	st.Status = StatusDone
	st.Mode = string(mode)
	st.Bytes = res.OutputSize
	st.Duration = res.Duration
	st.Chapters = res.Chapters
	st.HasCover = res.HasCover
	if p.Cfg.Store != nil {
		_ = p.Cfg.Store.UpdateBookDone(t.item.ASIN, final, string(mode), res.OutputSize, res.Duration, res.Chapters, res.HasCover)
		if pdfFinal != "" {
			_ = p.Cfg.Store.UpdateBookPDFOutput(t.item.ASIN, pdfFinal)
		}
	}
	if !p.Cfg.KeepSource && strictSubpathSafe(p.Cfg.WorkDir, workDir) == nil {
		_ = os.RemoveAll(workDir)
	}
	return st
}

func (p *Pipeline) processMultipart(ctx context.Context, t target, final, workDir string, st *BookState) *BookState {
	var paths []string
	totalDuration := 0.0
	totalBytes := int64(0)
	for i := range t.parts {
		part := &t.parts[i]
		if !store.ValidASIN(part.ASIN) {
			p.fail(st, t.item.ASIN, fmt.Errorf("part %d: invalid ASIN %q", i+1, part.ASIN))
			return st
		}
		partWork := filepath.Join(workDir, part.ASIN)
		p.Logf("  part %d/%d: %s", i+1, len(t.parts), part.ASIN)
		m4b, res, mode, err := p.fetchWithFallback(ctx, part, partWork)
		if err == nil && !durationOK(res.Duration, part.RuntimeLengthMin) {
			err = fmt.Errorf("decoded duration %.1f min is too short for %d min", res.Duration/60, part.RuntimeLengthMin)
		}
		if err != nil {
			if p.Cfg.Store != nil {
				_ = p.Cfg.Store.UpdatePart(t.item.ASIN, part.ASIN, "failed", "", "", err.Error(), 0)
			}
			p.fail(st, t.item.ASIN, fmt.Errorf("part %d: %w", i+1, err))
			return st
		}
		paths = append(paths, m4b)
		totalDuration += res.Duration
		totalBytes += res.OutputSize
		if p.Cfg.Store != nil {
			_ = mode
			_ = p.Cfg.Store.UpdatePart(t.item.ASIN, part.ASIN, "done", "", m4b, "", res.OutputSize)
		}
	}

	meta := p.metadataFor(ctx, t.item)
	mergedPath := filepath.Join(workDir, t.item.ASIN+".m4b")
	mres, err := merge.M4B(paths, meta, mergedPath)
	if err != nil {
		p.fail(st, t.item.ASIN, err)
		return st
	}
	if mres.Duration <= 0 || mres.Bytes <= 0 || !durationOK(mres.Duration, t.item.RuntimeLengthMin) {
		p.fail(st, t.item.ASIN, fmt.Errorf("merged file invalid (duration %.1f min vs %d min, bytes %d)", mres.Duration/60, t.item.RuntimeLengthMin, mres.Bytes))
		return st
	}
	if err := atomicCopy(mergedPath, final); err != nil {
		p.fail(st, t.item.ASIN, err)
		return st
	}
	pdfFinal := p.copyCompanionPDF(ctx, t.item.PDFURL, final)
	st.Status = StatusDone
	st.Mode = "merged"
	st.Bytes = mres.Bytes
	st.Duration = mres.Duration
	st.Chapters = mres.Chapters
	st.HasCover = mres.HasCover
	if p.Cfg.Store != nil {
		_ = p.Cfg.Store.UpdateBookDone(t.item.ASIN, final, "merged", mres.Bytes, mres.Duration, mres.Chapters, mres.HasCover)
		if pdfFinal != "" {
			_ = p.Cfg.Store.UpdateBookPDFOutput(t.item.ASIN, pdfFinal)
		}
	}
	if !p.Cfg.KeepSource && strictSubpathSafe(p.Cfg.WorkDir, workDir) == nil {
		_ = os.RemoveAll(workDir)
	}
	_ = totalDuration
	_ = totalBytes
	return st
}

// finalizeM4B rewrites a decrypted single/parent file through the metadata
// pipeline so API tags, cover, chapters, and the ASIN custom atom are present.
func (p *Pipeline) finalizeM4B(ctx context.Context, item *audible.LibraryItem, src, workDir string) (string, *merge.Result, error) {
	meta := p.metadataFor(ctx, item)
	chFile := filepath.Join(workDir, item.ASIN+".chapters.json")
	if ch := readChaptersFile(chFile); len(ch) > 0 {
		meta.Chapters = ch
	}
	out := filepath.Join(workDir, item.ASIN+".tagged.m4b")
	res, err := merge.M4B([]string{src}, meta, out)
	if err != nil {
		return src, nil, err
	}
	return out, res, nil
}

func (p *Pipeline) fail(st *BookState, asin string, err error) {
	st.Status = StatusFailed
	st.Error = err.Error()
	if p.Cfg.Store != nil {
		_ = p.Cfg.Store.UpdateBookFailed(asin, err.Error())
	}
}

func (p *Pipeline) modes() []decrypt.Mode {
	switch strings.ToLower(p.Cfg.Prefer) {
	case "aaxc":
		return []decrypt.Mode{decrypt.AAXC}
	case "aax":
		return []decrypt.Mode{decrypt.AAX}
	default:
		return []decrypt.Mode{decrypt.AAXC, decrypt.AAX}
	}
}

func (p *Pipeline) fetchWithFallback(ctx context.Context, item *audible.LibraryItem, workDir string) (string, *decrypt.Result, decrypt.Mode, error) {
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return "", nil, "", err
	}
	var lastErr error
	for _, mode := range p.modes() {
		m4b, res, err := p.fetchAndDecrypt(ctx, item, mode, workDir)
		if err != nil {
			lastErr = err
			p.Logf("  %s failed: %v", mode, err)
			continue
		}
		if res.Samples == 0 || res.Duration <= 0 {
			lastErr = fmt.Errorf("decrypt produced an invalid file (samples=%d duration=%.1f)", res.Samples, res.Duration)
			continue
		}
		return m4b, res, mode, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no usable mode")
	}
	return "", nil, "", lastErr
}

func (p *Pipeline) fetchAndDecrypt(ctx context.Context, item *audible.LibraryItem, mode decrypt.Mode, workDir string) (string, *decrypt.Result, error) {
	out := filepath.Join(workDir, item.ASIN+".m4b")
	switch mode {
	case decrypt.AAXC:
		lic, err := p.Client.LicenseAAXC(ctx, item.ASIN)
		if err != nil {
			return "", nil, err
		}
		if len(lic.Chapters) > 0 {
			_ = writeChaptersFile(filepath.Join(workDir, item.ASIN+".chapters.json"), lic.Chapters)
		}
		if lic.PDFURL != "" && item.PDFURL == "" {
			item.PDFURL = lic.PDFURL
		}
		if strings.EqualFold(lic.DRMType, "Mpeg") || (lic.DRMType == "" && len(lic.Key) == 0 && len(lic.IV) == 0) {
			src := filepath.Join(workDir, item.ASIN+".m4a")
			if isMP3Codec(lic.Codec) {
				src = filepath.Join(workDir, item.ASIN+".mp3")
			}
			if fi, err := os.Stat(src); err != nil || fi.Size() == 0 || p.Cfg.Overwrite {
				if _, err := p.Client.DownloadFile(ctx, lic.URL, src); err != nil {
					return "", nil, err
				}
			}
			if isMP3File(src) {
				mp3Out := filepath.Join(workDir, item.ASIN+".mp3")
				if src != mp3Out {
					_ = os.Rename(src, mp3Out)
				}
				fi, err := os.Stat(mp3Out)
				if err != nil {
					return "", nil, err
				}
				dur := float64(item.RuntimeLengthMin) * 60
				if dur <= 0 {
					dur = 1
				}
				return mp3Out, &decrypt.Result{
					Mode:       decrypt.AAXC,
					AudioType:  "mp3",
					Samples:    1,
					Duration:   dur,
					OutputSize: fi.Size(),
					Brand:      "MP3",
				}, nil
			}
			info, err := mp4.ReadInfo(src)
			if err != nil {
				return "", nil, fmt.Errorf("mpeg inspect: %w", err)
			}
			if err := atomicCopy(src, out); err != nil {
				return "", nil, err
			}
			return out, &decrypt.Result{
				Mode:       decrypt.AAXC,
				AudioType:  "mp4a",
				Samples:    info.Samples,
				Chapters:   info.Chapters,
				Duration:   info.Duration,
				HasCover:   info.HasCover,
				OutputSize: info.Bytes,
				Brand:      "M4B ",
			}, nil
		}
		if len(lic.Key) != 16 || len(lic.IV) != 16 {
			return "", nil, fmt.Errorf("license returned no voucher key/iv")
		}
		src := filepath.Join(workDir, item.ASIN+".aaxc")
		if fi, err := os.Stat(src); err != nil || fi.Size() == 0 || p.Cfg.Overwrite {
			if _, err := p.Client.DownloadFile(ctx, lic.URL, src); err != nil {
				return "", nil, err
			}
		}
		vraw, _ := json.MarshalIndent(map[string]string{
			"key": fmt.Sprintf("%x", lic.Key),
			"iv":  fmt.Sprintf("%x", lic.IV),
		}, "", "  ")
		if err := os.WriteFile(src+".voucher.json", vraw, 0o600); err != nil {
			return "", nil, err
		}
		res, err := decrypt.File(src, out, decrypt.AAXC, nil, lic.Key, lic.IV)
		return out, res, err

	case decrypt.AAX:
		codec, enhanced, ok := audible.PickAAXCodec(*item)
		if !ok {
			return "", nil, audible.ErrNotAAX{Title: item.Title}
		}
		loc, err := p.Client.AAXLocation(ctx, item.ASIN, enhanced)
		if err != nil {
			return "", nil, err
		}
		src := filepath.Join(workDir, item.ASIN+"-"+codec+".aax")
		if fi, err := os.Stat(src); err != nil || fi.Size() == 0 || p.Cfg.Overwrite {
			if _, err := p.Client.DownloadFile(ctx, loc, src); err != nil {
				return "", nil, err
			}
		}
		ab, err := p.Auth.ActivationBytes()
		if err != nil {
			abHex, ferr := audible.FetchActivationBytes(ctx, &p.Auth.File, p.Auth.Domain)
			if ferr != nil {
				return "", nil, ferr
			}
			ab, err = hex.DecodeString(abHex)
			if err != nil {
				return "", nil, err
			}
			p.Auth.SetActivationBytes(abHex)
		}
		res, err := decrypt.File(src, out, decrypt.AAX, ab, nil, nil)
		return out, res, err
	}
	return "", nil, fmt.Errorf("unknown mode %s", mode)
}

func (p *Pipeline) outputPath(t target) (string, error) {
	return outputPathForItem(p.Cfg.LibraryDir, p.Cfg.Naming, *t.item)
}

func outputPathForItem(libraryDir, naming string, item audible.LibraryItem) (string, error) {
	author := item.Author()
	if author == "" {
		author = "Unknown Author"
	}
	series, seriesPart := item.FirstSeries()
	vars := map[string]string{
		"author":      author,
		"title":       item.Title,
		"parentTitle": item.Title,
		"asin":        item.ASIN,
		"series":      series,
		"seriesPart":  seriesPart,
	}
	tmpl := naming
	if tmpl == "" {
		tmpl = DefaultNaming
	}
	rel := RenderNaming(tmpl, vars)
	if rel == "" {
		return "", fmt.Errorf("pipeline: empty output name for %s", item.ASIN)
	}
	final := filepath.Join(libraryDir, rel)
	if err := strictSubpathSafe(libraryDir, final); err != nil {
		return "", err
	}
	return final, nil
}

func (p *Pipeline) metadataFor(ctx context.Context, item *audible.LibraryItem) merge.Metadata {
	meta := merge.Metadata{
		ASIN:        item.ASIN,
		ParentASIN:  item.ASIN,
		Title:       item.Title,
		Subtitle:    item.Subtitle,
		Authors:     item.AuthorNames(),
		Narrators:   item.NarratorNames(),
		Publisher:   item.PublisherName,
		Description: item.DescriptionText(),
		Copyright:   item.Copyright,
		Genre:       item.GenreName(),
		Date:        item.ReleaseDate,
	}
	meta.Series, meta.SeriesPart = item.FirstSeries()
	if p.Cfg.Store != nil {
		if b, err := p.Cfg.Store.GetBook(item.ASIN); err == nil {
			if b.Title != "" {
				meta.Title = b.Title
			}
			if len(b.Authors) > 0 {
				meta.Authors = b.Authors
			}
			if len(b.Narrators) > 0 {
				meta.Narrators = b.Narrators
			}
			meta.Subtitle = b.Subtitle
			meta.Series = b.SeriesTitle
			meta.SeriesPart = b.SeriesSequence
			meta.Publisher = b.Publisher
			meta.Description = b.Description
			meta.Copyright = b.Copyright
			meta.Genre = b.Genre
			meta.Date = b.ReleaseDate
			if cover := p.fetchCover(ctx, b.CoverURL); cover != nil {
				meta.Cover = cover.Data
				meta.CoverType = cover.Type
			}
		}
	}
	if meta.Cover == nil {
		if cover := p.fetchCover(ctx, item.CoverURLForSize()); cover != nil {
			meta.Cover = cover.Data
			meta.CoverType = cover.Type
		}
	}
	return meta
}

type coverData struct {
	Data []byte
	Type uint32
}

func subpathSafe(base, target string) error {
	baseAbs, err := filepath.Abs(filepath.Clean(base))
	if err != nil {
		return fmt.Errorf("pipeline: invalid base path: %w", err)
	}
	targetAbs, err := filepath.Abs(filepath.Clean(target))
	if err != nil {
		return fmt.Errorf("pipeline: invalid target path: %w", err)
	}
	rel, err := filepath.Rel(baseAbs, targetAbs)
	if err != nil {
		return fmt.Errorf("pipeline: path check failed: %w", err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("pipeline: path %q escapes %q", target, base)
	}
	return nil
}

func strictSubpathSafe(base, target string) error {
	if err := subpathSafe(base, target); err != nil {
		return err
	}
	baseAbs, _ := filepath.Abs(filepath.Clean(base))
	targetAbs, _ := filepath.Abs(filepath.Clean(target))
	rel, err := filepath.Rel(baseAbs, targetAbs)
	if err != nil || rel == "." {
		return fmt.Errorf("pipeline: path %q must be inside %q", target, base)
	}
	return nil
}

func isLoopbackHostname(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func isPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	return !ip.IsLoopback() &&
		!ip.IsPrivate() &&
		!ip.IsLinkLocalUnicast() &&
		!ip.IsLinkLocalMulticast() &&
		!ip.IsMulticast() &&
		!ip.IsUnspecified()
}

func validateCoverURL(rawURL string, allowLoopback bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid cover URL")
	}
	host := u.Hostname()
	scheme := strings.ToLower(u.Scheme)
	if isLoopbackHostname(host) {
		if !allowLoopback {
			return nil, fmt.Errorf("loopback cover host refused")
		}
		if scheme != "http" && scheme != "https" {
			return nil, fmt.Errorf("unsupported cover scheme")
		}
		return u, nil
	}
	if scheme != "https" {
		return nil, fmt.Errorf("non-https cover URL refused")
	}
	if ip := net.ParseIP(host); ip != nil && !isPublicIP(ip) {
		return nil, fmt.Errorf("non-public cover IP refused")
	}
	return u, nil
}

func safePublicHTTPClient(rawURL string, timeout time.Duration) (*http.Client, *url.URL, func(), error) {
	parsed, err := validateCoverURL(rawURL, true)
	if err != nil {
		return nil, nil, nil, err
	}
	allowLoopback := isLoopbackHostname(parsed.Hostname())

	dialer := &net.Dialer{Timeout: 10 * time.Second}
	tr := &http.Transport{
		ResponseHeaderTimeout: 20 * time.Second,
		DialContext: func(dctx context.Context, network, addr string) (net.Conn, error) {
			host, port, serr := net.SplitHostPort(addr)
			if serr != nil {
				return nil, serr
			}
			if isLoopbackHostname(host) {
				if !allowLoopback {
					return nil, fmt.Errorf("loopback host refused")
				}
				return dialer.DialContext(dctx, network, addr)
			}
			ips, lerr := net.DefaultResolver.LookupIPAddr(dctx, host)
			if lerr != nil || len(ips) == 0 {
				return nil, fmt.Errorf("DNS resolution failed")
			}
			for _, ip := range ips {
				if !isPublicIP(ip.IP) {
					return nil, fmt.Errorf("host resolved to non-public IP")
				}
			}
			return dialer.DialContext(dctx, network, net.JoinHostPort(ips[0].IP.String(), port))
		},
	}

	client := &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many redirects")
			}
			if _, verr := validateCoverURL(req.URL.String(), false); verr != nil {
				return verr
			}
			return nil
		},
	}
	return client, parsed, tr.CloseIdleConnections, nil
}

func (p *Pipeline) fetchCover(ctx context.Context, rawURL string) *coverData {
	if rawURL == "" {
		return nil
	}
	client, parsed, cleanup, err := safePublicHTTPClient(rawURL, 30*time.Second)
	if err != nil {
		return nil
	}
	defer cleanup()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
	if err != nil || len(data) < 4 {
		return nil
	}
	switch {
	case bytes.HasPrefix(data, []byte{0xff, 0xd8, 0xff}):
		return &coverData{Data: data, Type: 13}
	case len(data) >= 8 && bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return &coverData{Data: data, Type: 14}
	default:
		return nil
	}
}

func downloadPDF(ctx context.Context, rawURL, dst string) error {
	if strings.TrimSpace(rawURL) == "" {
		return fmt.Errorf("empty PDF URL")
	}
	client, parsed, cleanup, err := safePublicHTTPClient(rawURL, 2*time.Minute)
	if err != nil {
		return err
	}
	defer cleanup()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("PDF download HTTP %d", resp.StatusCode)
	}

	const maxPDFSize = 250 << 20
	limited := io.LimitReader(resp.Body, maxPDFSize+1)
	var header [5]byte
	if _, err := io.ReadFull(limited, header[:]); err != nil {
		return fmt.Errorf("PDF read failed: %w", err)
	}
	if string(header[:]) != "%PDF-" {
		return fmt.Errorf("response is not a valid PDF")
	}

	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	out, err := os.CreateTemp(dir, ".audiliberate-pdf-*.tmp")
	if err != nil {
		return err
	}
	tmp := out.Name()
	cleanupTmp := func(e error) error {
		out.Close()
		_ = os.Remove(tmp)
		return e
	}
	if err := out.Chmod(0o644); err != nil {
		return cleanupTmp(err)
	}
	if _, err := out.Write(header[:]); err != nil {
		return cleanupTmp(err)
	}
	n, err := io.Copy(out, limited)
	if err != nil {
		return cleanupTmp(err)
	}
	if n+5 > maxPDFSize {
		return cleanupTmp(fmt.Errorf("companion PDF exceeds %d MB limit", maxPDFSize>>20))
	}
	if err := out.Sync(); err != nil {
		return cleanupTmp(err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (p *Pipeline) copyCompanionPDF(ctx context.Context, pdfURL, finalAudioPath string) string {
	if strings.TrimSpace(pdfURL) == "" {
		return ""
	}
	pdfFinal := strings.TrimSuffix(finalAudioPath, filepath.Ext(finalAudioPath)) + ".pdf"
	if err := downloadPDF(ctx, pdfURL, pdfFinal); err != nil {
		p.Logf("  companion PDF skipped: %v", err)
		return ""
	}
	p.Logf("  saved companion PDF: %s", pdfFinal)
	return pdfFinal
}

func writeChaptersFile(path string, chapters []audible.Chapter) error {
	raw, err := json.MarshalIndent(chapters, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	out, err := os.CreateTemp(dir, ".audiliberate-chapters-*.tmp")
	if err != nil {
		return err
	}
	tmp := out.Name()
	if _, err := out.Write(raw); err != nil {
		out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Chmod(0o644); err != nil {
		out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func readChaptersFile(path string) []merge.Chapter {
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var src []audible.Chapter
	if err := json.Unmarshal(raw, &src); err != nil {
		return nil
	}
	out := make([]merge.Chapter, 0, len(src))
	for _, c := range src {
		out = append(out, merge.Chapter{
			Start: float64(c.StartOffsetMs) / 1000.0,
			Title: c.Title,
		})
	}
	return out
}

func isMP3Codec(codec string) bool {
	return strings.Contains(strings.ToLower(codec), "mp3")
}

func isMP3File(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var hdr [4]byte
	n, err := io.ReadFull(f, hdr[:])
	if err != nil && n < 3 {
		return false
	}
	if string(hdr[:3]) == "ID3" {
		return true
	}
	// Raw MPEG frame sync (11 set bits) without ftyp MP4 signature.
	return n >= 2 && hdr[0] == 0xff && (hdr[1]&0xe0) == 0xe0
}

func durationOK(got float64, expectedMin int) bool {
	if expectedMin <= 0 {
		return got > 0
	}
	return got >= float64(expectedMin)*60*0.8
}

func targetTitle(t target) string {
	if len(t.parts) > 1 {
		return fmt.Sprintf("%s (%d parts)", t.item.Title, len(t.parts))
	}
	if t.item.ContentDeliveryType == "MultiPartBook" && len(t.parts) == 0 {
		return t.item.Title + " (multipart)"
	}
	return t.item.Title
}

func addedSince(item *audible.LibraryItem, since string) bool {
	date := item.PurchaseDate
	if date == "" {
		date = item.LibraryStatus.DateAdded
	}
	return dateAfter(date, since)
}

func bookAddedSince(b store.Book, since string) bool {
	date := b.PurchaseDate
	if date == "" {
		date = b.DateAdded
	}
	return dateAfter(date, since)
}

func parseSinceCutoff(since string) (time.Time, error) {
	if cutoff, err := time.Parse(time.RFC3339, since); err == nil {
		return cutoff, nil
	}
	if cutoff, err := time.Parse("2006-01-02", since); err == nil {
		return cutoff, nil
	}
	return time.Time{}, fmt.Errorf("pipeline: invalid -since date %q (use YYYY-MM-DD or RFC3339)", since)
}

func dateAfter(date, since string) bool {
	if date == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339, date)
	if err != nil {
		return true
	}
	cutoff, err := parseSinceCutoff(since)
	if err != nil {
		return false
	}
	return !t.Before(cutoff)
}

func atomicCopy(src, dst string) error {
	return atomicCopyProgress(context.Background(), src, dst, nil)
}

func atomicCopyProgress(ctx context.Context, src, dst string, onProgress func(written int64)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dstDir := filepath.Dir(dst)
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(dstDir, ".audiliberate-copy-*.tmp")
	if err != nil {
		return err
	}
	tmp := out.Name()
	cleanup := func() {
		_ = out.Close()
		_ = os.Remove(tmp)
	}
	if err := out.Chmod(0o644); err != nil {
		cleanup()
		return err
	}

	buf := make([]byte, 256*1024)
	var written, lastReported int64
	var lastTick time.Time
	for {
		if err := ctx.Err(); err != nil {
			cleanup()
			return err
		}
		nr, rerr := in.Read(buf)
		if nr > 0 {
			nw, werr := out.Write(buf[:nr])
			written += int64(nw)
			if werr != nil {
				cleanup()
				return werr
			}
			if nw != nr {
				cleanup()
				return io.ErrShortWrite
			}
			if err := ctx.Err(); err != nil {
				cleanup()
				return err
			}
			if onProgress != nil && (lastTick.IsZero() || time.Since(lastTick) >= 100*time.Millisecond) {
				onProgress(written)
				lastReported = written
				lastTick = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			cleanup()
			return rerr
		}
	}
	if onProgress != nil && written > lastReported {
		onProgress(written)
	}
	if err := ctx.Err(); err != nil {
		cleanup()
		return err
	}
	if err := out.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
