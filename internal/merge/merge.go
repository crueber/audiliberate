// Package merge concatenates decrypted AAX/AAXC parts into one M4B using the
// battle-tested mp4ff box model and sample-table writer.
package merge

import (
	"bufio"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/Eyevinn/mp4ff/mp4"
)

const audioChunkSamples = 1024

// Result summarizes a merged file.
type Result struct {
	Bytes    int64
	Duration float64
	Chapters int
	HasCover bool
}

// M4B merges parts into outPath. All parts must share the same audio timescale.
func M4B(parts []string, meta Metadata, outPath string) (*Result, error) {
	if len(parts) == 0 {
		return nil, fmt.Errorf("merge: no parts")
	}
	var ps []*part
	defer func() {
		for _, p := range ps {
			p.close()
		}
	}()
	for _, path := range parts {
		p, err := openPart(path)
		if err != nil {
			return nil, err
		}
		ps = append(ps, p)
	}
	first := ps[0]
	for i, p := range ps[1:] {
		if p.timescale != first.timescale {
			return nil, fmt.Errorf("merge: part %d has timescale %d, expected %d", i+2, p.timescale, first.timescale)
		}
	}

	totalDuration := 0.0
	for _, p := range ps {
		totalDuration += p.duration
	}
	const movieTimescale = 1000
	movieDuration := uint64(totalDuration*movieTimescale + 0.5)

	chaptersCorrupt := false
	for _, p := range ps {
		if p.chaptersCorrupt {
			chaptersCorrupt = true
			break
		}
	}
	chapters, chapterBytes, chapterSizes, chapterDurs := buildChapters(ps)
	if shouldUseAPIChapters(chapters, meta.Chapters, chaptersCorrupt) {
		chapters, chapterBytes, chapterSizes, chapterDurs = buildChaptersFromAPI(meta.Chapters, totalDuration)
	}
	meta.fillFromTags(first.tags)
	if meta.Cover == nil && first.cover != nil {
		meta.Cover = first.cover
		meta.CoverType = first.coverType
	}
	if meta.ASIN == "" {
		meta.ASIN = first.tags["com.audiliberate:ASIN"]
	}

	totalSamples := 0
	for _, p := range ps {
		totalSamples += int(p.stbl.Stsz.GetNrSamples())
	}
	if totalSamples == 0 {
		return nil, fmt.Errorf("merge: no audio samples")
	}

	audioSizes := make([]uint32, 0, totalSamples)
	var audioSttsCount, audioSttsDelta []uint32
	var audioDuration uint64
	for _, p := range ps {
		for i := 1; i <= int(p.stbl.Stsz.GetNrSamples()); i++ {
			audioSizes = append(audioSizes, p.stbl.Stsz.GetSampleSize(i))
		}
		if p.stbl.Stts != nil {
			audioSttsCount = append(audioSttsCount, p.stbl.Stts.SampleCount...)
			audioSttsDelta = append(audioSttsDelta, p.stbl.Stts.SampleTimeDelta...)
			for i := range p.stbl.Stts.SampleCount {
				audioDuration += uint64(p.stbl.Stts.SampleCount[i]) * uint64(p.stbl.Stts.SampleTimeDelta[i])
			}
		} else {
			n := p.stbl.Stsz.GetNrSamples()
			audioSttsCount = append(audioSttsCount, n)
			audioSttsDelta = append(audioSttsDelta, 1024)
			audioDuration += uint64(n) * 1024
		}
	}

	audioStts := &mp4.SttsBox{SampleCount: audioSttsCount, SampleTimeDelta: audioSttsDelta}
	audioStsz := &mp4.StszBox{SampleNumber: uint32(len(audioSizes)), SampleSize: audioSizes}
	numChunks := (totalSamples + audioChunkSamples - 1) / audioChunkSamples
	audioStsc := &mp4.StscBox{}
	if numChunks == 1 {
		if err := audioStsc.AddEntry(1, uint32(totalSamples), 1); err != nil {
			return nil, err
		}
	} else {
		if err := audioStsc.AddEntry(1, audioChunkSamples, 1); err != nil {
			return nil, err
		}
		if rem := uint32(totalSamples % audioChunkSamples); rem != 0 {
			if err := audioStsc.AddEntry(uint32(numChunks), rem, 1); err != nil {
				return nil, err
			}
		}
	}
	audioCo64 := &mp4.Co64Box{ChunkOffset: make([]uint64, numChunks)}

	audioStbl := mp4.NewStblBox()
	audioStbl.AddChild(sanitizeAudioStsd(first.stbl.Stsd))
	audioStbl.AddChild(audioStts)
	audioStbl.AddChild(audioStsc)
	audioStbl.AddChild(audioStsz)
	audioStbl.AddChild(audioCo64)

	audioMinf := mp4.NewMinfBox()
	audioMinf.AddChild(smhd(first))
	audioMinf.AddChild(dinf(first))
	audioMinf.AddChild(audioStbl)
	audioMdia := mp4.NewMdiaBox()
	audioMdia.AddChild(&mp4.MdhdBox{Version: boxVersion(audioDuration), Timescale: first.timescale, Duration: audioDuration})
	audioMdia.AddChild(&mp4.HdlrBox{HandlerType: "soun", Name: "SoundHandler"})
	audioMdia.AddChild(audioMinf)
	audioTrak := mp4.NewTrakBox()
	audioTrak.AddChild(&mp4.TkhdBox{Version: boxVersion(movieDuration), Flags: 3, TrackID: 1, Duration: movieDuration, Volume: mp4.Fixed16(0x0100)})

	chapterPart := firstPartWithText(ps)
	chapterTrack := len(chapterSizes) > 0
	const chapterTrackID = 2
	if chapterTrack {
		tref := &mp4.TrefBox{}
		tref.AddChild(&mp4.TrefTypeBox{Name: "chap", TrackIDs: []uint32{chapterTrackID}})
		audioTrak.AddChild(tref)
	}
	audioTrak.AddChild(audioMdia)

	var chapterCo64 *mp4.Co64Box
	var chapterTrak *mp4.TrakBox
	if chapterTrack {
		var chapterSttsCount, chapterSttsDelta []uint32
		var chapterTotal uint64
		for i, d := range chapterDurs {
			chapterSttsCount = append(chapterSttsCount, 1)
			chapterSttsDelta = append(chapterSttsDelta, d)
			chapterTotal += uint64(d)
			_ = i
		}
		chapterStbl := mp4.NewStblBox()
		if chapterPart != nil {
			chapterStbl.AddChild(chapterPart.chapterStbl.Stsd)
		} else {
			chapterStbl.AddChild(defaultChapterStsd())
		}
		chapterStbl.AddChild(&mp4.SttsBox{SampleCount: chapterSttsCount, SampleTimeDelta: chapterSttsDelta})
		chapterStsc := &mp4.StscBox{}
		_ = chapterStsc.AddEntry(1, 1, 1)
		chapterStbl.AddChild(chapterStsc)
		chapterStbl.AddChild(&mp4.StszBox{SampleNumber: uint32(len(chapterSizes)), SampleSize: chapterSizes})
		chapterCo64 = &mp4.Co64Box{ChunkOffset: make([]uint64, len(chapterSizes))}
		chapterStbl.AddChild(chapterCo64)

		chapterMinf := mp4.NewMinfBox()
		if chapterPart != nil {
			if gmhd := findGmhd(chapterPart); gmhd != nil {
				chapterMinf.AddChild(gmhd)
			} else {
				chapterMinf.AddChild(defaultChapterGmhd())
			}
			chapterMinf.AddChild(dinf(chapterPart))
		} else {
			chapterMinf.AddChild(defaultChapterGmhd())
			chapterMinf.AddChild(dinf(first))
		}
		chapterMinf.AddChild(chapterStbl)
		chapterMdia := mp4.NewMdiaBox()
		chapterMdia.AddChild(&mp4.MdhdBox{Version: boxVersion(chapterTotal), Timescale: 1000, Duration: chapterTotal})
		chapterMdia.AddChild(&mp4.HdlrBox{HandlerType: "text", Name: "ChapterHandler"})
		chapterMdia.AddChild(chapterMinf)
		chapterTrak = mp4.NewTrakBox()
		chapterTrak.AddChild(&mp4.TkhdBox{Version: boxVersion(movieDuration), Flags: 3, TrackID: chapterTrackID, Duration: movieDuration})
		chapterTrak.AddChild(chapterMdia)
	}

	nextTrackID := uint32(2)
	if chapterTrack {
		nextTrackID = 3
	}
	mvhd := &mp4.MvhdBox{
		Version:     boxVersion(movieDuration),
		Timescale:   movieTimescale,
		Duration:    movieDuration,
		NextTrackID: nextTrackID,
		Rate:        mp4.Fixed32(0x00010000),
		Volume:      mp4.Fixed16(0x0100),
	}
	moov := mp4.NewMoovBox()
	moov.AddChild(mvhd)
	moov.AddChild(audioTrak)
	if chapterTrak != nil {
		moov.AddChild(chapterTrak)
	}
	moov.AddChild(buildUdta(meta, chapters))

	ftyp := mp4.NewFtyp("M4B ", 0, []string{"M4B ", "M4A ", "mp42", "isom"})
	// One single mdat holds the concatenated audio samples followed by the
	// chapter text samples. Multiple mdat boxes are legal ISOBMFF but many
	// demuxers (including mp4ff itself) only accept one non-empty mdat.
	var audioBytes uint64
	for _, p := range ps {
		audioBytes += p.audioBytes
	}
	mdatBytes := audioBytes
	if chapterTrack {
		mdatBytes += uint64(len(chapterBytes))
	}
	mdat := &mp4.MdatBox{}
	mdat.SetLazyDataSize(mdatBytes)
	// Size() resolves whether the payload needs a 64-bit header before the
	// chunk offsets below are computed.
	_ = mdat.Size()

	dataBase := ftyp.Size() + moov.Size() + mdat.HeaderSize()
	var off uint64
	for c := 0; c < numChunks; c++ {
		audioCo64.ChunkOffset[c] = dataBase + off
		start := c * audioChunkSamples
		end := start + audioChunkSamples
		if end > len(audioSizes) {
			end = len(audioSizes)
		}
		for _, sz := range audioSizes[start:end] {
			off += uint64(sz)
		}
	}
	chapterBase := dataBase + audioBytes
	off = 0
	for i := range chapterSizes {
		if chapterCo64 != nil {
			chapterCo64.ChunkOffset[i] = chapterBase + off
		}
		off += uint64(chapterSizes[i])
	}

	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(filepath.Dir(outPath), ".audiliberate-merge-*.tmp")
	if err != nil {
		return nil, err
	}
	tmp := f.Name()
	if err := f.Chmod(0o644); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return nil, err
	}
	w := bufio.NewWriterSize(f, 1<<20)
	if err := ftyp.Encode(w); err != nil {
		f.Close()
		os.Remove(tmp)
		return nil, err
	}
	if err := moov.Encode(w); err != nil {
		f.Close()
		os.Remove(tmp)
		return nil, err
	}
	if err := mdat.Encode(w); err != nil {
		f.Close()
		os.Remove(tmp)
		return nil, err
	}
	workspace := make([]byte, 1<<20)
	for _, p := range ps {
		n := uint32(p.stbl.Stsz.GetNrSamples())
		if n == 0 {
			continue
		}
		if err := p.f.CopySampleData(w, p.file, p.audio, 1, n, workspace); err != nil {
			f.Close()
			os.Remove(tmp)
			return nil, fmt.Errorf("merge: copy %s: %w", p.path, err)
		}
	}
	if chapterTrack {
		if _, err := w.Write(chapterBytes); err != nil {
			f.Close()
			os.Remove(tmp)
			return nil, err
		}
	}
	if err := w.Flush(); err != nil {
		f.Close()
		os.Remove(tmp)
		return nil, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return nil, err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return nil, err
	}
	if err := os.Rename(tmp, outPath); err != nil {
		os.Remove(tmp)
		return nil, err
	}
	fi, err := os.Stat(outPath)
	if err != nil {
		return nil, err
	}
	return &Result{
		Bytes:    fi.Size(),
		Duration: totalDuration,
		Chapters: len(chapters),
		HasCover: meta.Cover != nil,
	}, nil
}

func boxVersion(dur uint64) byte {
	if dur > math.MaxUint32 {
		return 1
	}
	return 0
}

func smhd(p *part) mp4.Box {
	if p.audio != nil && p.audio.Mdia != nil && p.audio.Mdia.Minf != nil && p.audio.Mdia.Minf.Smhd != nil {
		return p.audio.Mdia.Minf.Smhd
	}
	return &mp4.SmhdBox{}
}

func dinf(p *part) mp4.Box {
	if p.audio != nil && p.audio.Mdia != nil && p.audio.Mdia.Minf != nil && p.audio.Mdia.Minf.Dinf != nil {
		return p.audio.Mdia.Minf.Dinf
	}
	if p.chapter != nil && p.chapter.Mdia != nil && p.chapter.Mdia.Minf != nil && p.chapter.Mdia.Minf.Dinf != nil {
		return p.chapter.Mdia.Minf.Dinf
	}
	return &mp4.DinfBox{Dref: mp4.CreateDref()}
}

func findGmhd(p *part) mp4.Box {
	if p.chapter == nil || p.chapter.Mdia == nil || p.chapter.Mdia.Minf == nil {
		return nil
	}
	for _, c := range p.chapter.Mdia.Minf.Children {
		if c.Type() == "gmhd" {
			return c
		}
	}
	return nil
}

func sanitizeAudioStsd(stsd *mp4.StsdBox) *mp4.StsdBox {
	if stsd == nil {
		return nil
	}
	for _, child := range stsd.Children {
		ase, ok := child.(*mp4.AudioSampleEntryBox)
		if !ok {
			continue
		}
		ase.Sinf = nil
		filtered := make([]mp4.Box, 0, len(ase.Children))
		for _, c := range ase.Children {
			switch c.Type() {
			case "free", "adrm", "aabd", "sinf":
				continue
			}
			filtered = append(filtered, c)
		}
		ase.Children = filtered
	}
	return stsd
}

func firstPartWithText(parts []*part) *part {
	for _, p := range parts {
		if !p.chaptersCorrupt && p.chapter != nil && p.chapterStbl != nil && p.chapterStbl.Stsd != nil {
			return p
		}
	}
	return nil
}

func buildChapters(parts []*part) ([]Chapter, []byte, []uint32, []uint32) {
	var chapters []Chapter
	var data []byte
	var sizes []uint32
	var durations []uint32
	const timescale = 1000
	var partOffset float64
	for pi, p := range parts {
		partDur := p.duration
		if len(p.chapterTitles) > 0 && p.chapterScale > 0 {
			starts := make([]float64, 0, len(p.chapterTitles))
			var t float64
			for _, d := range p.chapterDurs {
				starts = append(starts, t)
				t += float64(d) / float64(p.chapterScale)
			}
			for i, title := range p.chapterTitles {
				start := partOffset + starts[i]
				end := partOffset + partDur
				if i+1 < len(starts) {
					end = partOffset + starts[i+1]
				}
				if end <= start {
					end = start + 1
				}
				if strings.TrimSpace(title) == "" {
					title = fmt.Sprintf("Chapter %d", len(chapters)+1)
				}
				chapters = append(chapters, Chapter{Start: start, Title: title})
				durations = append(durations, uint32((end-start)*timescale+0.5))
				sample := chapterSample(title)
				data = append(data, sample...)
				sizes = append(sizes, uint32(len(sample)))
			}
		} else {
			title := fmt.Sprintf("Part %d", pi+1)
			chapters = append(chapters, Chapter{Start: partOffset, Title: title})
			durations = append(durations, uint32(partDur*timescale+0.5))
			sample := chapterSample(title)
			data = append(data, sample...)
			sizes = append(sizes, uint32(len(sample)))
		}
		partOffset += partDur
	}
	return chapters, data, sizes, durations
}

func isGenericChapterTitle(title string) bool {
	t := strings.TrimSpace(title)
	if t == "" {
		return true
	}
	for _, prefix := range []string{"Part ", "Chapter "} {
		if strings.HasPrefix(t, prefix) {
			if _, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(t, prefix))); err == nil {
				return true
			}
		}
	}
	return false
}

func shouldUseAPIChapters(embedded, api []Chapter, embeddedCorrupt bool) bool {
	if len(api) == 0 {
		return false
	}
	if embeddedCorrupt || len(embedded) == 0 {
		return true
	}
	allGeneric := true
	for _, c := range embedded {
		if !isGenericChapterTitle(c.Title) {
			allGeneric = false
			break
		}
	}
	if !allGeneric {
		return false
	}
	for _, c := range api {
		if !isGenericChapterTitle(c.Title) {
			return true
		}
	}
	return len(api) > len(embedded)
}

func buildChaptersFromAPI(api []Chapter, totalDuration float64) ([]Chapter, []byte, []uint32, []uint32) {
	sorted := append([]Chapter(nil), api...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return sorted[i].Start < sorted[j].Start
	})
	const timescale = 1000
	var (
		chapters  []Chapter
		data      []byte
		sizes     []uint32
		durations []uint32
	)
	for i, ch := range sorted {
		start := ch.Start
		if start < 0 {
			start = 0
		}
		if totalDuration > 0 && start > totalDuration {
			start = totalDuration
		}
		end := totalDuration
		if i+1 < len(sorted) {
			nextStart := sorted[i+1].Start
			if nextStart > start && (totalDuration <= 0 || nextStart <= totalDuration) {
				end = nextStart
			} else if totalDuration <= 0 {
				end = start + 1
			} else {
				end = start
			}
		}
		durMs := uint32((end-start)*timescale + 0.5)
		if durMs == 0 {
			durMs = 1
		}
		title := strings.TrimSpace(ch.Title)
		if title == "" {
			title = fmt.Sprintf("Chapter %d", i+1)
		}
		chapters = append(chapters, Chapter{Start: start, Title: title})
		durations = append(durations, durMs)
		sample := chapterSample(title)
		data = append(data, sample...)
		sizes = append(sizes, uint32(len(sample)))
	}
	return chapters, data, sizes, durations
}

func defaultChapterStsd() *mp4.StsdBox {
	entry := mp4.NewTextSampleEntryBox("text")
	entry.DataReferenceIndex = 1
	entry.DefaultStyle = mp4.TextStyleRecord{
		FontID:        1,
		FontSize:      12,
		TextColorRGBA: [4]byte{255, 255, 255, 255},
	}
	ftab := &mp4.FtabBox{
		Fonts: []mp4.FontRecord{{ID: 1, Name: "Sans-Serif"}},
	}
	entry.Ftab = ftab
	entry.Children = []mp4.Box{ftab}
	stsd := mp4.NewStsdBox()
	stsd.AddChild(entry)
	return stsd
}

func defaultChapterGmhd() mp4.Box {
	gmhd := mp4.NewGenericContainerBox("gmhd")
	gmhd.AddChild(&mp4.GminBox{
		GraphicsMode: 0x40,
		Opcolor:      [3]uint16{0x8000, 0x8000, 0x8000},
	})
	return gmhd
}

func chapterSample(title string) []byte {
	b := []byte(truncateUTF8(title, 65535))
	out := make([]byte, 2+len(b))
	out[0] = byte(len(b) >> 8)
	out[1] = byte(len(b))
	copy(out[2:], b)
	return out
}
