package pipeline

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"audiliberate/internal/audible"
	"audiliberate/internal/decrypt"
	"audiliberate/internal/merge"
	"audiliberate/internal/mp4"
	"audiliberate/internal/store"
)

// StageOptions configures one independent Download, Convert, or Move stage.
type StageOptions struct {
	OnBookStart    func(i, total int, asin, title string)
	OnByteProgress func(asin, title string, written, total int64)
	OnBookDone     func(i, total int, res BookResult)
	OnLog          func(msg string)
}

// BookResult summarizes the outcome for one book in a stage run.
type BookResult struct {
	ASIN       string     `json:"asin"`
	Title      string     `json:"title"`
	Stage      string     `json:"stage"`
	Status     BookStatus `json:"status"`
	Mode       string     `json:"mode,omitempty"`
	StagedPath string     `json:"stagedPath,omitempty"`
	OutputPath string     `json:"outputPath,omitempty"`
	Bytes      int64      `json:"bytes,omitempty"`
	Duration   float64    `json:"duration,omitempty"`
	Chapters   int        `json:"chapters,omitempty"`
	HasCover   bool       `json:"hasCover,omitempty"`
	Error      string     `json:"error,omitempty"`
}

type voucherFile struct {
	Key string `json:"key"`
	IV  string `json:"iv"`
}

type downloadResult struct {
	src          string
	voucherPath  string
	chaptersPath string
	pdfURL       string
	mode         string
	bytes        int64
}

func (p *Pipeline) stageLog(opts StageOptions, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if opts.OnLog != nil {
		opts.OnLog(msg)
		return
	}
	if p.Logf != nil {
		p.Logf("%s", msg)
	}
}

func normalizeASINs(asins []string) []string {
	seen := make(map[string]bool, len(asins))
	var out []string
	for _, a := range asins {
		a = strings.TrimSpace(a)
		if a == "" || seen[a] {
			continue
		}
		seen[a] = true
		out = append(out, a)
	}
	return out
}

// Download performs Stage 1: downloads encrypted AAXC/AAX source files, AAXC
// voucher keys, and cover art into WorkDir/<ASIN> and marks each book
// status='downloaded' in SQLite.
func (p *Pipeline) Download(ctx context.Context, asins []string, opts StageOptions) ([]BookResult, error) {
	if p.Cfg.Store == nil {
		return nil, fmt.Errorf("pipeline: database store is required for staged Download")
	}
	if p.Client == nil {
		return nil, fmt.Errorf("pipeline: Audible auth is required to download")
	}
	list := normalizeASINs(asins)
	if len(list) == 0 {
		return nil, fmt.Errorf("pipeline: no books selected")
	}

	results := make([]BookResult, 0, len(list))
	for i, asin := range list {
		if ctx.Err() != nil {
			return results, ctx.Err()
		}
		res := BookResult{ASIN: asin, Stage: "download"}
		b, err := p.Cfg.Store.GetBook(asin)
		if err != nil {
			res.Status = StatusFailed
			res.Error = fmt.Sprintf("book %s not found: %v", asin, err)
			results = append(results, res)
			if opts.OnBookDone != nil {
				opts.OnBookDone(i+1, len(list), res)
			}
			continue
		}
		res.Title = b.Title
		if opts.OnBookStart != nil {
			opts.OnBookStart(i+1, len(list), b.ASIN, b.Title)
		}
		p.stageLog(opts, "[%d/%d] Downloading %s", i+1, len(list), b.Title)

		res = p.downloadOne(ctx, b, opts)
		results = append(results, res)
		if opts.OnBookDone != nil {
			opts.OnBookDone(i+1, len(list), res)
		}
	}
	return results, nil
}

func (p *Pipeline) downloadOne(ctx context.Context, b store.Book, opts StageOptions) BookResult {
	res := BookResult{ASIN: b.ASIN, Title: b.Title, Stage: "download"}
	if !store.ValidASIN(b.ASIN) {
		res.Status = StatusFailed
		res.Error = fmt.Sprintf("invalid ASIN %q", b.ASIN)
		return res
	}
	workDir := filepath.Join(p.Cfg.WorkDir, b.ASIN)
	if err := strictSubpathSafe(p.Cfg.WorkDir, workDir); err != nil {
		res.Status = StatusFailed
		res.Error = err.Error()
		return res
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, err.Error())
		res.Status = StatusFailed
		res.Error = err.Error()
		return res
	}

	item := b.ToItem()
	coverPath := p.cacheCover(ctx, b, &item, workDir)

	onProgress := func(written, total int64) {
		if opts.OnByteProgress != nil {
			opts.OnByteProgress(b.ASIN, b.Title, written, total)
		}
	}

	if b.DeliveryType == "MultiPartBook" && !p.Cfg.ForceParts {
		parentWork := filepath.Join(workDir, "parent")
		dr, err := p.downloadItem(ctx, &item, parentWork, onProgress)
		if err == nil {
			pdfPath := p.cachePDF(ctx, b, dr.pdfURL, workDir, opts)
			if dbErr := p.Cfg.Store.UpdateBookDownloaded(b.ASIN, dr.src, dr.voucherPath, coverPath, dr.mode); dbErr != nil {
				res.Status = StatusFailed
				res.Error = dbErr.Error()
				return res
			}
			if dbErr := p.Cfg.Store.UpdateBookStagedExtras(b.ASIN, dr.chaptersPath, pdfPath); dbErr != nil {
				res.Status = StatusFailed
				res.Error = dbErr.Error()
				return res
			}
			p.stageLog(opts, "  downloaded (%s, %d MB): %s", dr.mode, dr.bytes>>20, dr.src)
			res.Status = StatusDone
			res.Mode = dr.mode
			res.StagedPath = dr.src
			res.Bytes = dr.bytes
			res.HasCover = coverPath != ""
			return res
		}
		p.stageLog(opts, "  whole-book parent download failed (%v); falling back to parts", err)
	}

	if b.DeliveryType == "MultiPartBook" {
		parts, err := p.partItems(ctx, b.ASIN)
		if err != nil {
			_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, err.Error())
			res.Status = StatusFailed
			res.Error = err.Error()
			return res
		}
		if len(parts) == 0 {
			msg := "no parts for multipart book"
			_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, msg)
			res.Status = StatusFailed
			res.Error = msg
			return res
		}
		var totalBytes int64
		for i := range parts {
			part := &parts[i]
			if !store.ValidASIN(part.ASIN) {
				msg := fmt.Sprintf("part %d: invalid ASIN %q", i+1, part.ASIN)
				_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, msg)
				res.Status = StatusFailed
				res.Error = msg
				return res
			}
			partWork := filepath.Join(workDir, part.ASIN)
			p.stageLog(opts, "  part %d/%d: %s", i+1, len(parts), part.ASIN)
			dr, err := p.downloadItem(ctx, part, partWork, onProgress)
			if err != nil {
				_ = p.Cfg.Store.UpdatePart(b.ASIN, part.ASIN, "failed", "", "", err.Error(), 0)
				msg := fmt.Sprintf("part %d: %v", i+1, err)
				_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, msg)
				res.Status = StatusFailed
				res.Error = msg
				return res
			}
			totalBytes += dr.bytes
			_ = p.Cfg.Store.UpdatePart(b.ASIN, part.ASIN, store.StatusDownloaded, dr.src, "", "", dr.bytes)
		}
		pdfPath := p.cachePDF(ctx, b, "", workDir, opts)
		if dbErr := p.Cfg.Store.UpdateBookDownloaded(b.ASIN, workDir, "", coverPath, "parts"); dbErr != nil {
			res.Status = StatusFailed
			res.Error = dbErr.Error()
			return res
		}
		if dbErr := p.Cfg.Store.UpdateBookStagedExtras(b.ASIN, "", pdfPath); dbErr != nil {
			res.Status = StatusFailed
			res.Error = dbErr.Error()
			return res
		}
		p.stageLog(opts, "  downloaded %d parts (%d MB)", len(parts), totalBytes>>20)
		res.Status = StatusDone
		res.Mode = "parts"
		res.StagedPath = workDir
		res.Bytes = totalBytes
		res.HasCover = coverPath != ""
		return res
	}

	dr, err := p.downloadItem(ctx, &item, workDir, onProgress)
	if err != nil {
		_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, err.Error())
		res.Status = StatusFailed
		res.Error = err.Error()
		return res
	}
	pdfPath := p.cachePDF(ctx, b, dr.pdfURL, workDir, opts)
	if dbErr := p.Cfg.Store.UpdateBookDownloaded(b.ASIN, dr.src, dr.voucherPath, coverPath, dr.mode); dbErr != nil {
		res.Status = StatusFailed
		res.Error = dbErr.Error()
		return res
	}
	if dbErr := p.Cfg.Store.UpdateBookStagedExtras(b.ASIN, dr.chaptersPath, pdfPath); dbErr != nil {
		res.Status = StatusFailed
		res.Error = dbErr.Error()
		return res
	}
	p.stageLog(opts, "  downloaded (%s, %d MB): %s", dr.mode, dr.bytes>>20, dr.src)
	res.Status = StatusDone
	res.Mode = dr.mode
	res.StagedPath = dr.src
	res.Bytes = dr.bytes
	res.HasCover = coverPath != ""
	return res
}

func (p *Pipeline) cacheCover(ctx context.Context, b store.Book, item *audible.LibraryItem, workDir string) string {
	if !p.Cfg.Overwrite && b.StagedCoverPath != "" && subpathSafe(p.Cfg.WorkDir, b.StagedCoverPath) == nil {
		if fi, err := os.Stat(b.StagedCoverPath); err == nil && fi.Size() > 0 {
			return b.StagedCoverPath
		}
	}
	coverURL := b.CoverURL
	if coverURL == "" {
		coverURL = item.CoverURLForSize()
	}
	cover := p.fetchCover(ctx, coverURL)
	if cover == nil {
		return ""
	}
	ext := ".jpg"
	if cover.Type == 14 {
		ext = ".png"
	}
	dst := filepath.Join(workDir, "cover"+ext)
	if err := os.WriteFile(dst, cover.Data, 0o644); err != nil {
		return ""
	}
	return dst
}

func (p *Pipeline) cachePDF(ctx context.Context, b store.Book, licPDFURL, workDir string, opts StageOptions) string {
	if b.StagedPDFPath != "" && subpathSafe(p.Cfg.WorkDir, b.StagedPDFPath) == nil {
		if fi, err := os.Stat(b.StagedPDFPath); err == nil && fi.Size() > 0 && !p.Cfg.Overwrite {
			return b.StagedPDFPath
		}
	}
	pdfURL := b.PDFURL
	if licPDFURL != "" {
		pdfURL = licPDFURL
	}
	if pdfURL == "" {
		return ""
	}
	dst := filepath.Join(workDir, b.ASIN+".pdf")
	if fi, err := os.Stat(dst); err == nil && fi.Size() > 0 && !p.Cfg.Overwrite {
		return dst
	}
	if err := downloadPDF(ctx, pdfURL, dst); err != nil {
		p.stageLog(opts, "  companion PDF skipped: %v", err)
		return ""
	}
	return dst
}

func (p *Pipeline) downloadItem(ctx context.Context, item *audible.LibraryItem, workDir string, onProgress func(written, total int64)) (downloadResult, error) {
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return downloadResult{}, err
	}
	var lastErr error
	for _, m := range p.modes() {
		switch m {
		case decrypt.AAXC:
			lic, lerr := p.Client.LicenseAAXC(ctx, item.ASIN)
			if lerr != nil {
				lastErr = lerr
				continue
			}
			var chPath string
			if len(lic.Chapters) > 0 {
				cand := filepath.Join(workDir, item.ASIN+".chapters.json")
				if werr := writeChaptersFile(cand, lic.Chapters); werr == nil {
					chPath = cand
				}
			}
			pdfURL := item.PDFURL
			if lic.PDFURL != "" {
				pdfURL = lic.PDFURL
			}
			if strings.EqualFold(lic.DRMType, "Mpeg") || (lic.DRMType == "" && len(lic.Key) == 0 && len(lic.IV) == 0) {
				dest := filepath.Join(workDir, item.ASIN+".m4a")
				if isMP3Codec(lic.Codec) {
					dest = filepath.Join(workDir, item.ASIN+".mp3")
				}
				var n int64
				if fi, serr := os.Stat(dest); serr == nil && fi.Size() > 0 && !p.Cfg.Overwrite {
					n = fi.Size()
					if onProgress != nil {
						onProgress(n, n)
					}
				} else {
					n, lerr = p.Client.DownloadFileWithProgress(ctx, lic.URL, dest, onProgress)
					if lerr != nil {
						lastErr = lerr
						continue
					}
				}
				mode := "mpeg"
				if isMP3File(dest) {
					mode = "mpeg-mp3"
					mp3Dest := filepath.Join(workDir, item.ASIN+".mp3")
					if dest != mp3Dest {
						if rerr := os.Rename(dest, mp3Dest); rerr == nil {
							dest = mp3Dest
						}
					}
				}
				return downloadResult{
					src:          dest,
					chaptersPath: chPath,
					pdfURL:       pdfURL,
					mode:         mode,
					bytes:        n,
				}, nil
			}
			if len(lic.Key) != 16 || len(lic.IV) != 16 {
				lastErr = fmt.Errorf("license returned no voucher key/iv")
				continue
			}
			dest := filepath.Join(workDir, item.ASIN+".aaxc")
			vpath := dest + ".voucher.json"
			vraw, _ := json.MarshalIndent(voucherFile{
				Key: fmt.Sprintf("%x", lic.Key),
				IV:  fmt.Sprintf("%x", lic.IV),
			}, "", "  ")
			if werr := os.WriteFile(vpath, vraw, 0o600); werr != nil {
				lastErr = werr
				continue
			}
			var n int64
			if fi, serr := os.Stat(dest); serr == nil && fi.Size() > 0 && !p.Cfg.Overwrite {
				n = fi.Size()
				if onProgress != nil {
					onProgress(n, n)
				}
			} else {
				n, lerr = p.Client.DownloadFileWithProgress(ctx, lic.URL, dest, onProgress)
				if lerr != nil {
					lastErr = lerr
					continue
				}
			}
			return downloadResult{
				src:          dest,
				voucherPath:  vpath,
				chaptersPath: chPath,
				pdfURL:       pdfURL,
				mode:         string(decrypt.AAXC),
				bytes:        n,
			}, nil

		case decrypt.AAX:
			codec, enhanced, ok := audible.PickAAXCodec(*item)
			if !ok {
				lastErr = audible.ErrNotAAX{Title: item.Title}
				continue
			}
			loc, lerr := p.Client.AAXLocation(ctx, item.ASIN, enhanced)
			if lerr != nil {
				lastErr = lerr
				continue
			}
			if _, abErr := p.ensureActivationBytes(ctx); abErr != nil {
				lastErr = abErr
				continue
			}
			dest := filepath.Join(workDir, item.ASIN+"-"+codec+".aax")
			var n int64
			if fi, serr := os.Stat(dest); serr == nil && fi.Size() > 0 && !p.Cfg.Overwrite {
				n = fi.Size()
				if onProgress != nil {
					onProgress(n, n)
				}
			} else {
				n, lerr = p.Client.DownloadFileWithProgress(ctx, loc, dest, onProgress)
				if lerr != nil {
					lastErr = lerr
					continue
				}
			}
			return downloadResult{
				src:    dest,
				pdfURL: item.PDFURL,
				mode:   string(decrypt.AAX),
				bytes:  n,
			}, nil
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no usable download mode")
	}
	return downloadResult{}, lastErr
}

func (p *Pipeline) ensureActivationBytes(ctx context.Context) ([]byte, error) {
	if p.Auth == nil {
		return nil, fmt.Errorf("pipeline: activation bytes require Audible auth")
	}
	if ab, err := p.Auth.ActivationBytes(); err == nil {
		return ab, nil
	}
	abHex, err := audible.FetchActivationBytes(ctx, &p.Auth.File, p.Auth.Domain)
	if err != nil {
		return nil, err
	}
	ab, err := hex.DecodeString(abHex)
	if err != nil {
		return nil, err
	}
	p.Auth.SetActivationBytes(abHex)
	return ab, nil
}

// Convert performs Stage 2: decrypts staged AAX/AAXC files (merging parts if
// needed) into one tagged, chaptered M4B inside WorkDir/<ASIN> and marks each
// book status='converted' in SQLite.
func (p *Pipeline) Convert(ctx context.Context, asins []string, opts StageOptions) ([]BookResult, error) {
	if p.Cfg.Store == nil {
		return nil, fmt.Errorf("pipeline: database store is required for staged Convert")
	}
	list := normalizeASINs(asins)
	if len(list) == 0 {
		return nil, fmt.Errorf("pipeline: no books selected")
	}

	results := make([]BookResult, 0, len(list))
	for i, asin := range list {
		if ctx.Err() != nil {
			return results, ctx.Err()
		}
		res := BookResult{ASIN: asin, Stage: "convert"}
		b, err := p.Cfg.Store.GetBook(asin)
		if err != nil {
			res.Status = StatusFailed
			res.Error = fmt.Sprintf("book %s not found: %v", asin, err)
			results = append(results, res)
			if opts.OnBookDone != nil {
				opts.OnBookDone(i+1, len(list), res)
			}
			continue
		}
		res.Title = b.Title
		if opts.OnBookStart != nil {
			opts.OnBookStart(i+1, len(list), b.ASIN, b.Title)
		}
		p.stageLog(opts, "[%d/%d] Converting %s", i+1, len(list), b.Title)

		res = p.convertOne(ctx, b, opts)
		results = append(results, res)
		if opts.OnBookDone != nil {
			opts.OnBookDone(i+1, len(list), res)
		}
	}
	return results, nil
}

func (p *Pipeline) convertOne(ctx context.Context, b store.Book, opts StageOptions) BookResult {
	res := BookResult{ASIN: b.ASIN, Title: b.Title, Stage: "convert"}
	if !store.ValidASIN(b.ASIN) {
		res.Status = StatusFailed
		res.Error = fmt.Sprintf("invalid ASIN %q", b.ASIN)
		return res
	}
	if b.StagedSourcePath == "" {
		res.Status = StatusFailed
		res.Error = "book has not been downloaded yet"
		return res
	}
	if err := subpathSafe(p.Cfg.WorkDir, b.StagedSourcePath); err != nil {
		_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, err.Error())
		res.Status = StatusFailed
		res.Error = err.Error()
		return res
	}
	if b.StagedVoucherPath != "" {
		if err := subpathSafe(p.Cfg.WorkDir, b.StagedVoucherPath); err != nil {
			_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, err.Error())
			res.Status = StatusFailed
			res.Error = err.Error()
			return res
		}
	}
	if _, err := os.Stat(b.StagedSourcePath); err != nil {
		msg := fmt.Sprintf("staged source missing (%v); download again", err)
		_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, msg)
		res.Status = StatusFailed
		res.Error = msg
		return res
	}

	workDir := filepath.Join(p.Cfg.WorkDir, b.ASIN)
	if err := strictSubpathSafe(p.Cfg.WorkDir, workDir); err != nil {
		res.Status = StatusFailed
		res.Error = err.Error()
		return res
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, err.Error())
		res.Status = StatusFailed
		res.Error = err.Error()
		return res
	}
	stagedM4B := filepath.Join(workDir, b.ASIN+".m4b")
	meta := p.metadataFromBook(ctx, b)

	mode := strings.ToLower(b.StagedMode)
	if mode == "" {
		switch strings.ToLower(filepath.Ext(b.StagedSourcePath)) {
		case ".aaxc":
			mode = string(decrypt.AAXC)
		case ".aax":
			mode = string(decrypt.AAX)
		case ".m4a", ".mp4", ".m4b":
			mode = "mpeg"
		case ".mp3":
			mode = "mpeg-mp3"
		default:
			mode = "parts"
		}
	}
	if mode == "mpeg" && isMP3File(b.StagedSourcePath) {
		mode = "mpeg-mp3"
	}

	if mode == "mpeg-mp3" {
		stagedMP3 := filepath.Join(workDir, b.ASIN+".mp3")
		if b.StagedSourcePath != stagedMP3 {
			if err := atomicCopy(b.StagedSourcePath, stagedMP3); err != nil {
				_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, err.Error())
				res.Status = StatusFailed
				res.Error = err.Error()
				return res
			}
		}
		fi, err := os.Stat(stagedMP3)
		if err != nil {
			_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, err.Error())
			res.Status = StatusFailed
			res.Error = err.Error()
			return res
		}
		dur := float64(b.RuntimeMin) * 60
		if dur <= 0 {
			dur = 1
		}
		hasCover := meta.Cover != nil
		if err := p.Cfg.Store.UpdateBookConverted(b.ASIN, stagedMP3, fi.Size(), dur, len(meta.Chapters), hasCover, "mpeg"); err != nil {
			res.Status = StatusFailed
			res.Error = err.Error()
			return res
		}
		p.stageLog(opts, "  converted (mpeg-mp3 passthrough, %.1f MB)", float64(fi.Size())/(1024*1024))
		res.Status = StatusDone
		res.Mode = "mpeg"
		res.StagedPath = stagedMP3
		res.Bytes = fi.Size()
		res.Duration = dur
		res.Chapters = len(meta.Chapters)
		res.HasCover = hasCover
		return res
	}

	if mode == "mpeg" {
		info, err := mp4.ReadInfo(b.StagedSourcePath)
		if err != nil {
			msg := fmt.Sprintf("mpeg inspect: %v", err)
			_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, msg)
			res.Status = StatusFailed
			res.Error = msg
			return res
		}
		if info.Samples == 0 || info.Duration <= 0 || !durationOK(info.Duration, b.RuntimeMin) {
			msg := fmt.Sprintf("mpeg duration %.1f min is too short for %d min", info.Duration/60, b.RuntimeMin)
			_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, msg)
			res.Status = StatusFailed
			res.Error = msg
			return res
		}
		bytes, dur, chapters, hasCover := info.Bytes, info.Duration, info.Chapters, info.HasCover
		if mres, merr := merge.M4B([]string{b.StagedSourcePath}, meta, stagedM4B); merr == nil {
			bytes, dur, chapters, hasCover = mres.Bytes, mres.Duration, mres.Chapters, mres.HasCover
		} else {
			p.stageLog(opts, "  metadata rewrite failed (keeping mpeg audio): %v", merr)
			if b.StagedSourcePath != stagedM4B {
				if cerr := atomicCopy(b.StagedSourcePath, stagedM4B); cerr != nil {
					_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, cerr.Error())
					res.Status = StatusFailed
					res.Error = cerr.Error()
					return res
				}
			}
		}
		if err := p.Cfg.Store.UpdateBookConverted(b.ASIN, stagedM4B, bytes, dur, chapters, hasCover, "mpeg"); err != nil {
			res.Status = StatusFailed
			res.Error = err.Error()
			return res
		}
		p.stageLog(opts, "  converted (mpeg passthrough, %.1f min, %d chapters, cover=%v)", dur/60, chapters, hasCover)
		res.Status = StatusDone
		res.Mode = "mpeg"
		res.StagedPath = stagedM4B
		res.Bytes = bytes
		res.Duration = dur
		res.Chapters = chapters
		res.HasCover = hasCover
		return res
	}

	if mode == "parts" {
		parts, err := p.Cfg.Store.ListParts(b.ASIN)
		if err != nil || len(parts) == 0 {
			msg := "no downloaded parts recorded for multipart book"
			if err != nil {
				msg = err.Error()
			}
			_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, msg)
			res.Status = StatusFailed
			res.Error = msg
			return res
		}
		partItems, _ := p.Cfg.Store.PartItems(b.ASIN)
		runtimeByASIN := map[string]int{}
		for _, pi := range partItems {
			runtimeByASIN[pi.ASIN] = pi.RuntimeLengthMin
		}

		var partM4Bs []string
		for idx, part := range parts {
			if !store.ValidASIN(part.ASIN) {
				msg := fmt.Sprintf("part %d (%s): invalid ASIN", idx+1, part.ASIN)
				_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, msg)
				res.Status = StatusFailed
				res.Error = msg
				return res
			}
			if part.SourcePath == "" {
				msg := fmt.Sprintf("part %d (%s) has no downloaded file", idx+1, part.ASIN)
				_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, msg)
				res.Status = StatusFailed
				res.Error = msg
				return res
			}
			if err := subpathSafe(p.Cfg.WorkDir, part.SourcePath); err != nil {
				_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, err.Error())
				res.Status = StatusFailed
				res.Error = err.Error()
				return res
			}
			partM4B := filepath.Join(workDir, part.ASIN, part.ASIN+".m4b")
			dres, err := p.decryptSourceFile(ctx, part.SourcePath, "", partM4B)
			if err == nil && !durationOK(dres.Duration, runtimeByASIN[part.ASIN]) {
				err = fmt.Errorf("decoded duration %.1f min is too short for %d min", dres.Duration/60, runtimeByASIN[part.ASIN])
			}
			if err != nil {
				_ = p.Cfg.Store.UpdatePart(b.ASIN, part.ASIN, "failed", part.SourcePath, "", err.Error(), 0)
				msg := fmt.Sprintf("part %d: %v", idx+1, err)
				_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, msg)
				res.Status = StatusFailed
				res.Error = msg
				return res
			}
			_ = p.Cfg.Store.UpdatePart(b.ASIN, part.ASIN, "done", part.SourcePath, partM4B, "", dres.OutputSize)
			partM4Bs = append(partM4Bs, partM4B)
		}

		mres, err := merge.M4B(partM4Bs, meta, stagedM4B)
		if err != nil {
			_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, err.Error())
			res.Status = StatusFailed
			res.Error = err.Error()
			return res
		}
		if mres.Duration <= 0 || mres.Bytes <= 0 || !durationOK(mres.Duration, b.RuntimeMin) {
			msg := fmt.Sprintf("merged file invalid (duration %.1f min vs %d min, bytes %d)", mres.Duration/60, b.RuntimeMin, mres.Bytes)
			_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, msg)
			res.Status = StatusFailed
			res.Error = msg
			return res
		}
		if err := p.Cfg.Store.UpdateBookConverted(b.ASIN, stagedM4B, mres.Bytes, mres.Duration, mres.Chapters, mres.HasCover, "merged"); err != nil {
			res.Status = StatusFailed
			res.Error = err.Error()
			return res
		}
		p.stageLog(opts, "  converted (merged, %.1f min, %d chapters, cover=%v)", mres.Duration/60, mres.Chapters, mres.HasCover)
		res.Status = StatusDone
		res.Mode = "merged"
		res.StagedPath = stagedM4B
		res.Bytes = mres.Bytes
		res.Duration = mres.Duration
		res.Chapters = mres.Chapters
		res.HasCover = mres.HasCover
		return res
	}

	rawM4B := filepath.Join(workDir, b.ASIN+".raw.m4b")
	dres, err := p.decryptSourceFile(ctx, b.StagedSourcePath, b.StagedVoucherPath, rawM4B)
	if err != nil {
		_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, err.Error())
		res.Status = StatusFailed
		res.Error = err.Error()
		return res
	}
	if dres.Samples == 0 || dres.Duration <= 0 || !durationOK(dres.Duration, b.RuntimeMin) {
		msg := fmt.Sprintf("decoded duration %.1f min is too short for %d min", dres.Duration/60, b.RuntimeMin)
		_ = os.Remove(rawM4B)
		_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, msg)
		res.Status = StatusFailed
		res.Error = msg
		return res
	}

	bytes, dur, chapters, hasCover := dres.OutputSize, dres.Duration, dres.Chapters, dres.HasCover
	if mres, merr := merge.M4B([]string{rawM4B}, meta, stagedM4B); merr == nil {
		_ = os.Remove(rawM4B)
		bytes, dur, chapters, hasCover = mres.Bytes, mres.Duration, mres.Chapters, mres.HasCover
	} else {
		p.stageLog(opts, "  metadata rewrite failed (keeping decrypted file): %v", merr)
		if rerr := os.Rename(rawM4B, stagedM4B); rerr != nil {
			_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, rerr.Error())
			res.Status = StatusFailed
			res.Error = rerr.Error()
			return res
		}
	}

	if err := p.Cfg.Store.UpdateBookConverted(b.ASIN, stagedM4B, bytes, dur, chapters, hasCover, string(dres.Mode)); err != nil {
		res.Status = StatusFailed
		res.Error = err.Error()
		return res
	}
	p.stageLog(opts, "  converted (%s, %.1f min, %d chapters, cover=%v)", dres.Mode, dur/60, chapters, hasCover)
	res.Status = StatusDone
	res.Mode = string(dres.Mode)
	res.StagedPath = stagedM4B
	res.Bytes = bytes
	res.Duration = dur
	res.Chapters = chapters
	res.HasCover = hasCover
	return res
}

func (p *Pipeline) decryptSourceFile(ctx context.Context, srcPath, voucherPath, outPath string) (*decrypt.Result, error) {
	lower := strings.ToLower(srcPath)
	if strings.HasSuffix(lower, ".aaxc") || voucherPath != "" {
		if voucherPath == "" {
			voucherPath = srcPath + ".voucher.json"
		}
		raw, err := os.ReadFile(voucherPath)
		if err != nil {
			return nil, fmt.Errorf("read voucher %s: %w", voucherPath, err)
		}
		var vf voucherFile
		if err := json.Unmarshal(raw, &vf); err != nil {
			return nil, fmt.Errorf("parse voucher %s: %w", voucherPath, err)
		}
		key, err := hex.DecodeString(strings.TrimSpace(vf.Key))
		if err != nil {
			return nil, fmt.Errorf("bad voucher key: %w", err)
		}
		iv, err := hex.DecodeString(strings.TrimSpace(vf.IV))
		if err != nil {
			return nil, fmt.Errorf("bad voucher iv: %w", err)
		}
		return decrypt.File(srcPath, outPath, decrypt.AAXC, nil, key, iv)
	}
	ab, err := p.ensureActivationBytes(ctx)
	if err != nil {
		return nil, err
	}
	return decrypt.File(srcPath, outPath, decrypt.AAX, ab, nil, nil)
}

func (p *Pipeline) metadataFromBook(ctx context.Context, b store.Book) merge.Metadata {
	meta := merge.Metadata{
		ASIN:        b.ASIN,
		ParentASIN:  b.ParentASIN,
		Title:       b.Title,
		Subtitle:    b.Subtitle,
		Authors:     b.Authors,
		Narrators:   b.Narrators,
		Series:      b.SeriesTitle,
		SeriesPart:  b.SeriesSequence,
		Publisher:   b.Publisher,
		Description: b.Description,
		Copyright:   b.Copyright,
		Genre:       b.Genre,
		Date:        b.ReleaseDate,
	}
	if meta.ParentASIN == "" {
		meta.ParentASIN = b.ASIN
	}
	if b.StagedChaptersPath != "" && subpathSafe(p.Cfg.WorkDir, b.StagedChaptersPath) == nil {
		meta.Chapters = readChaptersFile(b.StagedChaptersPath)
	}
	if b.StagedCoverPath != "" && subpathSafe(p.Cfg.WorkDir, b.StagedCoverPath) == nil {
		if data, err := os.ReadFile(b.StagedCoverPath); err == nil && len(data) > 0 {
			meta.Cover = data
			meta.CoverType = 13
			if strings.HasSuffix(strings.ToLower(b.StagedCoverPath), ".png") || strings.HasPrefix(string(data), "\x89PNG") {
				meta.CoverType = 14
			}
			return meta
		}
	}
	if cover := p.fetchCover(ctx, b.CoverURL); cover != nil {
		meta.Cover = cover.Data
		meta.CoverType = cover.Type
	}
	return meta
}

var moveRenameFile = os.Rename

// Move performs Stage 3: moves converted M4Bs into <destDir>/<Author>/<Book>/<Book>.m4b
// (according to Cfg.Naming), cleans staging unless KeepSource is true, and marks
// each book status='done' in SQLite.
func (p *Pipeline) Move(ctx context.Context, asins []string, destDir string, opts StageOptions) ([]BookResult, error) {
	if p.Cfg.Store == nil {
		return nil, fmt.Errorf("pipeline: database store is required for staged Move")
	}
	if destDir == "" {
		destDir = p.Cfg.LibraryDir
	}
	if destDir == "" {
		return nil, fmt.Errorf("pipeline: destination directory is required")
	}
	list := normalizeASINs(asins)
	if len(list) == 0 {
		return nil, fmt.Errorf("pipeline: no books selected")
	}

	results := make([]BookResult, 0, len(list))
	for i, asin := range list {
		if ctx.Err() != nil {
			return results, ctx.Err()
		}
		res := BookResult{ASIN: asin, Stage: "move"}
		b, err := p.Cfg.Store.GetBook(asin)
		if err != nil {
			res.Status = StatusFailed
			res.Error = fmt.Sprintf("book %s not found: %v", asin, err)
			results = append(results, res)
			if opts.OnBookDone != nil {
				opts.OnBookDone(i+1, len(list), res)
			}
			continue
		}
		res.Title = b.Title
		if opts.OnBookStart != nil {
			opts.OnBookStart(i+1, len(list), b.ASIN, b.Title)
		}
		p.stageLog(opts, "[%d/%d] Moving %s", i+1, len(list), b.Title)

		res = p.moveOne(ctx, b, destDir, opts)
		results = append(results, res)
		if opts.OnBookDone != nil {
			opts.OnBookDone(i+1, len(list), res)
		}
		if ctx.Err() != nil {
			return results, ctx.Err()
		}
	}
	return results, nil
}

func (p *Pipeline) moveOne(ctx context.Context, b store.Book, destDir string, opts StageOptions) BookResult {
	res := BookResult{ASIN: b.ASIN, Title: b.Title, Stage: "move"}
	if !store.ValidASIN(b.ASIN) {
		res.Status = StatusFailed
		res.Error = fmt.Sprintf("invalid ASIN %q", b.ASIN)
		return res
	}
	if b.StagedM4BPath == "" {
		res.Status = StatusFailed
		res.Error = "book has not been converted yet"
		return res
	}
	if err := subpathSafe(p.Cfg.WorkDir, b.StagedM4BPath); err != nil {
		_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, err.Error())
		res.Status = StatusFailed
		res.Error = err.Error()
		return res
	}
	srcInfo, err := os.Stat(b.StagedM4BPath)
	if err != nil || srcInfo.Size() == 0 {
		msg := "converted M4B missing from staging; convert again"
		if err != nil {
			msg = fmt.Sprintf("converted M4B missing (%v); convert again", err)
		}
		_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, msg)
		res.Status = StatusFailed
		res.Error = msg
		return res
	}

	final, err := outputPathForItem(destDir, p.Cfg.Naming, b.ToItem())
	if err != nil {
		_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, err.Error())
		res.Status = StatusFailed
		res.Error = err.Error()
		return res
	}
	if strings.EqualFold(filepath.Ext(b.StagedM4BPath), ".mp3") {
		final = strings.TrimSuffix(final, filepath.Ext(final)) + ".mp3"
	}
	res.OutputPath = final

	if !p.Cfg.Overwrite {
		if fi, serr := os.Stat(final); serr == nil && fi.Size() > 0 {
			p.stageLog(opts, "  skipped (already exists): %s", final)
			res.Status = StatusSkipped
			res.Bytes = fi.Size()
			return res
		}
	} else if fi, serr := os.Stat(final); serr == nil && fi.Size() > 0 {
		p.stageLog(opts, "  replacing existing: %s", final)
	}

	// Plan companion PDF move upfront so totalBytes reflects both files.
	var (
		pdfCand     string
		pdfSize     int64
		movePDF     bool
		existingPDF string
	)
	if b.StagedPDFPath != "" && subpathSafe(p.Cfg.WorkDir, b.StagedPDFPath) == nil {
		if pdfInfo, perr := os.Stat(b.StagedPDFPath); perr == nil && pdfInfo.Size() > 0 {
			candPDF := strings.TrimSuffix(final, filepath.Ext(final)) + ".pdf"
			if strictSubpathSafe(destDir, candPDF) == nil {
				if p.Cfg.Overwrite || func() bool { fi, se := os.Stat(candPDF); return se != nil || fi.Size() == 0 }() {
					pdfCand = candPDF
					pdfSize = pdfInfo.Size()
					movePDF = true
				} else {
					existingPDF = candPDF
				}
			}
		}
	}

	totalBytes := srcInfo.Size() + pdfSize
	emitProgress := func(written int64) {
		if opts.OnByteProgress != nil && totalBytes > 0 {
			if written > totalBytes {
				written = totalBytes
			}
			opts.OnByteProgress(b.ASIN, b.Title, written, totalBytes)
		}
	}

	emitProgress(0)
	if err := moveFileVerified(ctx, b.StagedM4BPath, final, srcInfo.Size(), emitProgress); err != nil {
		if ctx.Err() == nil {
			_ = p.Cfg.Store.UpdateBookFailed(b.ASIN, err.Error())
		}
		res.Status = StatusFailed
		res.Error = err.Error()
		return res
	}

	finalPDF := existingPDF
	if movePDF {
		if merr := moveFileVerified(ctx, b.StagedPDFPath, pdfCand, pdfSize, func(written int64) {
			emitProgress(srcInfo.Size() + written)
		}); merr != nil {
			p.stageLog(opts, "  companion PDF move failed: %v", merr)
		} else {
			finalPDF = pdfCand
		}
	}
	emitProgress(totalBytes)

	cleared := false
	if !p.Cfg.KeepSource {
		workDir := filepath.Join(p.Cfg.WorkDir, b.ASIN)
		if strictSubpathSafe(p.Cfg.WorkDir, workDir) == nil {
			if err := os.RemoveAll(workDir); err == nil {
				cleared = true
			}
		}
	}
	bytes := b.OutputBytes
	if bytes <= 0 {
		bytes = srcInfo.Size()
	}
	if err := p.Cfg.Store.UpdateBookMoved(b.ASIN, final, bytes, b.Duration, b.Chapters, b.HasCover, b.Mode, cleared); err != nil {
		res.Status = StatusFailed
		res.Error = err.Error()
		return res
	}
	if finalPDF != "" {
		_ = p.Cfg.Store.UpdateBookPDFOutput(b.ASIN, finalPDF)
		p.stageLog(opts, "  moved PDF: %s", finalPDF)
	}

	p.stageLog(opts, "  moved: %s", final)
	res.Status = StatusDone
	res.Mode = b.Mode
	res.Bytes = bytes
	res.Duration = b.Duration
	res.Chapters = b.Chapters
	res.HasCover = b.HasCover
	return res
}

func moveFileVerified(ctx context.Context, src, dst string, wantSize int64, onProgress func(written int64)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := moveRenameFile(src, dst); err != nil {
		if cerr := atomicCopyProgress(ctx, src, dst, onProgress); cerr != nil {
			return cerr
		}
		_ = os.Remove(src)
	} else if onProgress != nil {
		onProgress(wantSize)
	}
	fi, err := os.Stat(dst)
	if err != nil {
		return err
	}
	if fi.Size() != wantSize {
		return fmt.Errorf("moved file size mismatch (%d != %d)", fi.Size(), wantSize)
	}
	return nil
}
