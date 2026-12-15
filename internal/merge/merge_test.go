package merge

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	internalmp4 "audiliberate/internal/mp4"

	"github.com/Eyevinn/mp4ff/mp4"
)

// synthPart describes a tiny, deterministic M4B part: an AAC-looking audio
// track plus a QuickTime text chapter track. The sample bytes are not real AAC
// (the test never decodes them); the point is to exercise the box/sample-table
// rewrite in M4B.
type synthPart struct {
	samples        int
	sampleSize     uint32
	sampleDelta    uint32
	sampleValue    byte
	chapterTitle   []string
	chapterDelta   uint32
	injectFreeInSE bool
}

// writeSynthPart builds a minimal progressive M4B with one audio track and one
// text chapter track, with correct stsc/co64 offsets.
func writeSynthPart(t *testing.T, path string, sp synthPart) {
	t.Helper()

	const audioTimescale = 44100
	const chapterTimescale = 1000

	audioDuration := uint64(sp.samples) * uint64(sp.sampleDelta)
	audioMS := audioDuration * 1000 / audioTimescale

	// Audio track.
	audioStsd := mp4.NewStsdBox()
	ase := mp4.CreateAudioSampleEntryBox("mp4a", 2, 16, audioTimescale, mp4.CreateEsdsBox([]byte{0x12, 0x10}))
	if sp.injectFreeInSE {
		ase.AddChild(mp4.NewFreeBox(make([]byte, 32)))
	}
	audioStsd.AddChild(ase)
	audioSizes := make([]uint32, sp.samples)
	for i := range audioSizes {
		audioSizes[i] = sp.sampleSize
	}
	audioStsc := &mp4.StscBox{}
	if err := audioStsc.AddEntry(1, uint32(sp.samples), 1); err != nil {
		t.Fatal(err)
	}
	audioCo64 := &mp4.Co64Box{ChunkOffset: []uint64{0}}
	audioStbl := mp4.NewStblBox()
	audioStbl.AddChild(audioStsd)
	audioStbl.AddChild(&mp4.SttsBox{SampleCount: []uint32{uint32(sp.samples)}, SampleTimeDelta: []uint32{sp.sampleDelta}})
	audioStbl.AddChild(audioStsc)
	audioStbl.AddChild(&mp4.StszBox{SampleNumber: uint32(sp.samples), SampleSize: audioSizes})
	audioStbl.AddChild(audioCo64)
	audioMinf := mp4.NewMinfBox()
	audioMinf.AddChild(&mp4.SmhdBox{})
	audioMinf.AddChild(&mp4.DinfBox{Dref: mp4.CreateDref()})
	audioMinf.AddChild(audioStbl)
	audioMdia := mp4.NewMdiaBox()
	audioMdia.AddChild(&mp4.MdhdBox{Version: 0, Timescale: audioTimescale, Duration: audioDuration})
	audioMdia.AddChild(&mp4.HdlrBox{HandlerType: "soun", Name: "SoundHandler"})
	audioMdia.AddChild(audioMinf)
	audioTrak := mp4.NewTrakBox()
	audioTrak.AddChild(&mp4.TkhdBox{Version: 0, Flags: 3, TrackID: 1, Duration: audioMS, Volume: mp4.Fixed16(0x0100)})
	audioTrak.AddChild(audioMdia)

	// Chapter text track: one chapter sample per chunk.
	var chapterData []byte
	chapterSizes := make([]uint32, 0, len(sp.chapterTitle))
	for _, title := range sp.chapterTitle {
		sample := chapterSample(title)
		chapterSizes = append(chapterSizes, uint32(len(sample)))
		chapterData = append(chapterData, sample...)
	}
	chapterCo64 := &mp4.Co64Box{ChunkOffset: make([]uint64, len(chapterSizes))}
	chapterStsc := &mp4.StscBox{}
	if len(chapterSizes) > 0 {
		if err := chapterStsc.AddEntry(1, 1, 1); err != nil {
			t.Fatal(err)
		}
	}
	chapterSttsCount := make([]uint32, len(chapterSizes))
	chapterSttsDelta := make([]uint32, len(chapterSizes))
	for i := range chapterSizes {
		chapterSttsCount[i] = 1
		chapterSttsDelta[i] = sp.chapterDelta
	}
	chapterStsd := mp4.NewStsdBox()
	chapterStsd.AddChild(&mp4.QuickTimeTextSampleEntryBox{DataReferenceIndex: 1, FontSize: 12, FontName: "Serif"})
	chapterStbl := mp4.NewStblBox()
	chapterStbl.AddChild(chapterStsd)
	chapterStbl.AddChild(&mp4.SttsBox{SampleCount: chapterSttsCount, SampleTimeDelta: chapterSttsDelta})
	chapterStbl.AddChild(chapterStsc)
	chapterStbl.AddChild(&mp4.StszBox{SampleNumber: uint32(len(chapterSizes)), SampleSize: chapterSizes})
	chapterStbl.AddChild(chapterCo64)
	chapterMinf := mp4.NewMinfBox()
	chapterMinf.AddChild(&mp4.DinfBox{Dref: mp4.CreateDref()})
	chapterMinf.AddChild(chapterStbl)
	chapterMdia := mp4.NewMdiaBox()
	chapterMdia.AddChild(&mp4.MdhdBox{Version: 0, Timescale: chapterTimescale, Duration: uint64(len(chapterSizes)) * uint64(sp.chapterDelta)})
	chapterMdia.AddChild(&mp4.HdlrBox{HandlerType: "text", Name: "ChapterHandler"})
	chapterMdia.AddChild(chapterMinf)
	chapterTrak := mp4.NewTrakBox()
	chapterTrak.AddChild(&mp4.TkhdBox{Version: 0, Flags: 3, TrackID: 2, Duration: audioMS})
	chapterTrak.AddChild(chapterMdia)

	mvhd := &mp4.MvhdBox{
		Version:     0,
		Timescale:   1000,
		Duration:    audioMS,
		NextTrackID: 3,
		Rate:        mp4.Fixed32(0x00010000),
		Volume:      mp4.Fixed16(0x0100),
	}
	moov := mp4.NewMoovBox()
	moov.AddChild(mvhd)
	moov.AddChild(audioTrak)
	moov.AddChild(chapterTrak)

	ftyp := mp4.NewFtyp("M4B ", 0, []string{"M4B ", "M4A ", "mp42", "isom"})
	mdat := &mp4.MdatBox{}
	mdat.SetLazyDataSize(uint64(sp.samples)*uint64(sp.sampleSize) + uint64(len(chapterData)))

	audioBase := ftyp.Size() + moov.Size() + mdat.HeaderSize()
	audioCo64.ChunkOffset[0] = audioBase
	chapterBase := audioBase + uint64(sp.samples)*uint64(sp.sampleSize)
	var off uint64
	for i, size := range chapterSizes {
		chapterCo64.ChunkOffset[i] = chapterBase + off
		off += uint64(size)
	}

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
	audioData := bytes.Repeat([]byte{sp.sampleValue}, sp.samples*int(sp.sampleSize))
	buf.Write(audioData)
	buf.Write(chapterData)

	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestM4BMergesTwoParts(t *testing.T) {
	dir := t.TempDir()
	p1 := filepath.Join(dir, "part1.m4b")
	p2 := filepath.Join(dir, "part2.m4b")
	writeSynthPart(t, p1, synthPart{
		samples:      100,
		sampleSize:   16,
		sampleDelta:  1024,
		sampleValue:  0x11,
		chapterTitle: []string{"Chapter 1", "Chapter 2"},
		chapterDelta: 1161,
	})
	writeSynthPart(t, p2, synthPart{
		samples:      60,
		sampleSize:   24,
		sampleDelta:  1024,
		sampleValue:  0x22,
		chapterTitle: []string{"Chapter 3"},
		chapterDelta: 1393,
	})

	out := filepath.Join(dir, "out.m4b")
	meta := Metadata{
		ASIN:       "B000TEST",
		ParentASIN: "B000PARENT",
		Title:      "Synthetic Merge",
		Authors:    []string{"A. Author"},
		Narrators:  []string{"N. Narrator"},
		Publisher:  "Test Publisher",
		Genre:      "Audiobook",
		Date:       "2026",
		Cover:      []byte{0xff, 0xd8, 0xff, 0xd9},
		CoverType:  mp4.DataTypeJPEG,
	}
	res, err := M4B([]string{p1, p2}, meta, out)
	if err != nil {
		t.Fatalf("M4B: %v", err)
	}
	if res.Chapters != 3 {
		t.Errorf("chapters = %d, want 3", res.Chapters)
	}
	if !res.HasCover {
		t.Error("HasCover = false, want true")
	}
	wantDuration := float64(100+60) * 1024 / 44100
	if diff := res.Duration - wantDuration; diff > 0.01 || diff < -0.01 {
		t.Errorf("duration = %.3fs, want %.3fs", res.Duration, wantDuration)
	}

	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	mp4f, err := mp4.DecodeFile(f)
	if err != nil {
		t.Fatalf("decode merged output: %v", err)
	}
	moov := mp4f.Moov
	if moov == nil || moov.Mvhd == nil {
		t.Fatal("merged output has no moov/mvhd")
	}
	if moov.Mvhd.NextTrackID != 3 {
		t.Errorf("nextTrackID = %d, want 3", moov.Mvhd.NextTrackID)
	}
	var audio, text *mp4.TrakBox
	for _, trak := range moov.Traks {
		if trak.Mdia == nil || trak.Mdia.Hdlr == nil {
			t.Fatal("track without mdia/hdlr")
		}
		switch trak.Mdia.Hdlr.HandlerType {
		case "soun":
			if audio != nil {
				t.Error("more than one audio track")
			}
			audio = trak
		case "text":
			if text != nil {
				t.Error("more than one text track")
			}
			text = trak
		}
	}
	if audio == nil {
		t.Fatal("no audio track")
	}
	if text == nil {
		t.Fatal("no text (chapter) track")
	}
	n := int(audio.Mdia.Minf.Stbl.Stsz.GetNrSamples())
	if n != 160 {
		t.Errorf("audio samples = %d, want 160", n)
	}
	// Reading all sample bytes validates the rewritten stsc/co64 offsets.
	data, err := mp4f.ReadSampleData(audio, 1, uint32(n), f, nil)
	if err != nil {
		t.Fatalf("read merged audio samples: %v", err)
	}
	wantBytes := 100*16 + 60*24
	if len(data) != wantBytes {
		t.Errorf("audio sample bytes = %d, want %d", len(data), wantBytes)
	}
	if got := data[0]; got != 0x11 {
		t.Errorf("first sample byte = %#x, want 0x11", got)
	}
	if got := data[100*16]; got != 0x22 {
		t.Errorf("first sample byte of part 2 = %#x, want 0x22", got)
	}

	chapters, err := mp4f.ReadSampleData(text, 1, text.Mdia.Minf.Stbl.Stsz.GetNrSamples(), f, nil)
	if err != nil {
		t.Fatalf("read chapter samples: %v", err)
	}
	if !bytes.Contains(chapters, []byte("Chapter 1")) || !bytes.Contains(chapters, []byte("Chapter 3")) {
		t.Errorf("chapter samples missing titles: %q", chapters)
	}

	// udta/meta/ilst with tags and cover, plus the Nero chpl box.
	var udta *mp4.UdtaBox
	for _, child := range moov.Children {
		if u, ok := child.(*mp4.UdtaBox); ok {
			udta = u
		}
	}
	if udta == nil {
		t.Fatal("no udta box")
	}
	var ilst *mp4.IlstBox
	var chpl *mp4.ChplBox
	for _, child := range udta.Children {
		switch b := child.(type) {
		case *mp4.MetaBox:
			for _, cc := range b.Children {
				if i, ok := cc.(*mp4.IlstBox); ok {
					ilst = i
				}
			}
		case *mp4.ChplBox:
			chpl = b
		}
	}
	if ilst == nil {
		t.Fatal("no udta/meta/ilst box")
	}
	if chpl == nil {
		t.Fatal("no chpl box")
	}
	if len(chpl.Chapters) != 3 {
		t.Errorf("chpl chapters = %d, want 3", len(chpl.Chapters))
	}
	if len(chpl.Chapters) > 1 {
		wantStart := uint64(1161 * 10000)
		got := chpl.Chapters[1].Start
		if got < wantStart-1 || got > wantStart {
			t.Errorf("chapter 2 start = %d, want ~%d", got, wantStart)
		}
	}
	foundCover, foundASIN, foundTitle := false, false, false
	for _, item := range ilst.Children {
		switch item.Type() {
		case "covr":
			foundCover = true
		case "----":
			for _, d := range dataBoxes(item) {
				if string(d.Data) == "B000TEST" {
					foundASIN = true
				}
			}
		case "\xa9nam":
			for _, d := range dataBoxes(item) {
				if string(d.Data) == "Synthetic Merge" {
					foundTitle = true
				}
			}
		}
	}
	if !foundCover {
		t.Error("no covr atom")
	}
	if !foundASIN {
		t.Error("no custom ASIN atom")
	}
	if !foundTitle {
		t.Error("no ©nam title atom")
	}

	// No leftover temporary output.
	if _, err := os.Stat(out + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("temporary file left behind: %v", err)
	}
}

func TestM4B64BitDurationBoxes(t *testing.T) {
	dir := t.TempDir()
	p1 := filepath.Join(dir, "long.m4b")
	// Use a large sampleDelta so total audio duration > math.MaxUint32 (~27h at 44100 Hz)
	// with only a handful of samples.
	writeSynthPart(t, p1, synthPart{
		samples:     10,
		sampleSize:  16,
		sampleDelta: 500_000_000, // 10 * 500M = 5B > MaxUint32
		sampleValue: 0x33,
	})
	out := filepath.Join(dir, "out.m4b")
	if _, err := M4B([]string{p1}, Metadata{ASIN: "B000LONG", Title: "Long Book"}, out); err != nil {
		t.Fatalf("M4B: %v", err)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	mp4f, err := mp4.DecodeFile(f)
	if err != nil {
		t.Fatalf("DecodeFile: %v", err)
	}
	var audio *mp4.TrakBox
	for _, trak := range mp4f.Moov.Traks {
		if trak.Mdia != nil && trak.Mdia.Hdlr != nil && trak.Mdia.Hdlr.HandlerType == "soun" {
			audio = trak
		}
	}
	if audio == nil {
		t.Fatal("missing audio track")
	}
	mdhd := audio.Mdia.Mdhd
	if mdhd.Version != 1 || mdhd.Duration != 5_000_000_000 {
		t.Fatalf("mdhd version=%d duration=%d, want version=1 duration=5000000000", mdhd.Version, mdhd.Duration)
	}
	if got := boxVersion(math.MaxUint32); got != 0 {
		t.Fatalf("boxVersion(MaxUint32)=%d, want 0", got)
	}
	if got := boxVersion(math.MaxUint32 + 1); got != 1 {
		t.Fatalf("boxVersion(MaxUint32+1)=%d, want 1", got)
	}
}

func TestM4BSynthesizesTextTrackFromAPIChapters(t *testing.T) {
	dir := t.TempDir()
	p1 := filepath.Join(dir, "no_chapters.m4a")
	writeSynthPart(t, p1, synthPart{
		samples:     80,
		sampleSize:  16,
		sampleDelta: 1024,
		sampleValue: 0x44,
	})
	out := filepath.Join(dir, "with_api_chapters.m4b")
	apiChapters := []Chapter{
		{Start: 0.0, Title: "Prologue"},
		{Start: 0.9, Title: "Chapter One: Arrival"},
	}
	res, err := M4B([]string{p1}, Metadata{
		ASIN:     "B000APICH",
		Title:    "API Chapter Book",
		Chapters: apiChapters,
	}, out)
	if err != nil {
		t.Fatalf("M4B: %v", err)
	}
	if res.Chapters != 2 {
		t.Fatalf("res.Chapters=%d, want 2", res.Chapters)
	}

	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	mp4f, err := mp4.DecodeFile(f)
	if err != nil {
		t.Fatalf("DecodeFile: %v", err)
	}
	var text *mp4.TrakBox
	for _, trak := range mp4f.Moov.Traks {
		if trak.Mdia != nil && trak.Mdia.Hdlr != nil && trak.Mdia.Hdlr.HandlerType == "text" {
			text = trak
		}
	}
	if text == nil {
		t.Fatal("missing synthesized text chapter track")
	}
	data, err := mp4f.ReadSampleData(text, 1, text.Mdia.Minf.Stbl.Stsz.GetNrSamples(), f, nil)
	if err != nil {
		t.Fatalf("ReadSampleData(text): %v", err)
	}
	if !bytes.Contains(data, []byte("Prologue")) || !bytes.Contains(data, []byte("Chapter One: Arrival")) {
		t.Fatalf("synthesized text track missing chapter titles: %q", data)
	}
}

func TestM4BSizeZeroMdat(t *testing.T) {
	dir := t.TempDir()
	inPath := filepath.Join(dir, "eof_mdat.m4b")
	writeSynthPart(t, inPath, synthPart{
		samples:      100,
		sampleSize:   16,
		sampleDelta:  1024,
		sampleValue:  0x55,
		chapterTitle: []string{"Opening", "Second"},
		chapterDelta: 1161,
	})

	f, err := os.OpenFile(inPath, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		t.Fatal(err)
	}
	topBoxes, err := internalmp4.ScanTopLevel(f, fi.Size())
	if err != nil {
		f.Close()
		t.Fatal(err)
	}
	var mdatBox *internalmp4.TopLevelBox
	for i := range topBoxes {
		if topBoxes[i].Type == "mdat" {
			mdatBox = &topBoxes[i]
		}
	}
	if mdatBox == nil {
		f.Close()
		t.Fatal("missing mdat box")
	}
	if _, err := f.WriteAt([]byte{0, 0, 0, 0}, mdatBox.Offset); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if _, err := mp4.DecodeFile(f, mp4.WithDecodeMode(mp4.DecModeLazyMdat)); err == nil {
		f.Close()
		t.Fatal("expected mp4ff.DecodeFile to fail on size-0 mdat")
	}
	f.Close()

	out := filepath.Join(dir, "merged.m4b")
	res, err := M4B([]string{inPath}, Metadata{ASIN: "B000EOF01", Title: "EOF Mdat"}, out)
	if err != nil {
		t.Fatalf("M4B failed on size-0 mdat: %v", err)
	}
	if res.Chapters != 2 {
		t.Fatalf("chapters = %d, want 2", res.Chapters)
	}

	outFile, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer outFile.Close()
	mp4f, err := mp4.DecodeFile(outFile)
	if err != nil {
		t.Fatalf("decode merged output: %v", err)
	}
	if mp4f.Mdat == nil || mp4f.Mdat.Size() <= 8 {
		t.Fatalf("invalid merged mdat: %+v", mp4f.Mdat)
	}
	var audio *mp4.TrakBox
	for _, trak := range mp4f.Moov.Traks {
		if trak.Mdia != nil && trak.Mdia.Hdlr != nil && trak.Mdia.Hdlr.HandlerType == "soun" {
			audio = trak
		}
	}
	if audio == nil {
		t.Fatal("missing audio track")
	}
	gotAudio, err := mp4f.ReadSampleData(audio, 1, 100, outFile, nil)
	if err != nil {
		t.Fatalf("ReadSampleData: %v", err)
	}
	if !bytes.Equal(gotAudio, bytes.Repeat([]byte{0x55}, 100*16)) {
		t.Fatalf("audio bytes corrupted after size-0 mdat merge")
	}
}

func TestM4BOver255ChaptersAndLongTitles(t *testing.T) {
	dir := t.TempDir()

	t.Run("300_chapters_omits_chpl", func(t *testing.T) {
		p1 := filepath.Join(dir, "ch300.m4b")
		titles := make([]string, 300)
		titles[0] = strings.Repeat("😀", 70) // 280 UTF-8 bytes
		for i := 1; i < len(titles); i++ {
			titles[i] = fmt.Sprintf("Section %d", i+1)
		}
		writeSynthPart(t, p1, synthPart{
			samples:      600,
			sampleSize:   16,
			sampleDelta:  1024,
			sampleValue:  0x33,
			chapterTitle: titles,
			chapterDelta: 46,
		})
		out := filepath.Join(dir, "out300.m4b")
		res, err := M4B([]string{p1}, Metadata{ASIN: "B000CH300", Title: "300 Chapters"}, out)
		if err != nil {
			t.Fatalf("M4B: %v", err)
		}
		if res.Chapters != 300 {
			t.Fatalf("res.Chapters = %d, want 300", res.Chapters)
		}

		f, err := os.Open(out)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		mp4f, err := mp4.DecodeFile(f)
		if err != nil {
			t.Fatalf("DecodeFile: %v", err)
		}
		udta := findUdta(mp4f.Moov)
		if udta == nil {
			t.Fatal("missing udta")
		}
		for _, child := range udta.Children {
			if _, ok := child.(*mp4.ChplBox); ok {
				t.Fatal("unexpected chpl box when chapters > 255")
			}
		}
		var text *mp4.TrakBox
		for _, trak := range mp4f.Moov.Traks {
			if trak.Mdia != nil && trak.Mdia.Hdlr != nil && trak.Mdia.Hdlr.HandlerType == "text" {
				text = trak
			}
		}
		if text == nil {
			t.Fatal("missing text track")
		}
		if got := text.Mdia.Minf.Stbl.Stsz.GetNrSamples(); got != 300 {
			t.Fatalf("text samples = %d, want 300", got)
		}
		data, err := mp4f.ReadSampleData(text, 300, 300, f, nil)
		if err != nil {
			t.Fatalf("ReadSampleData(300): %v", err)
		}
		if !bytes.Contains(data, []byte("Section 300")) {
			t.Fatalf("last chapter missing Section 300: %q", data)
		}
	})

	t.Run("long_title_truncates_utf8_in_chpl", func(t *testing.T) {
		p1 := filepath.Join(dir, "longtitle.m4b")
		longTitle := "Intro " + strings.Repeat("😀", 65) // 6 + 260 = 266 bytes
		writeSynthPart(t, p1, synthPart{
			samples:      80,
			sampleSize:   16,
			sampleDelta:  1024,
			sampleValue:  0x44,
			chapterTitle: []string{longTitle, "Chapter 2"},
			chapterDelta: 900,
		})
		out := filepath.Join(dir, "outlongtitle.m4b")
		if _, err := M4B([]string{p1}, Metadata{ASIN: "B000LONGCH", Title: "Long Chapter"}, out); err != nil {
			t.Fatalf("M4B: %v", err)
		}
		f, err := os.Open(out)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		mp4f, err := mp4.DecodeFile(f)
		if err != nil {
			t.Fatalf("DecodeFile: %v", err)
		}
		udta := findUdta(mp4f.Moov)
		var chpl *mp4.ChplBox
		for _, child := range udta.Children {
			if c, ok := child.(*mp4.ChplBox); ok {
				chpl = c
			}
		}
		if chpl == nil || len(chpl.Chapters) != 2 {
			t.Fatalf("expected 2 chpl chapters, got %+v", chpl)
		}
		got := chpl.Chapters[0].Title
		if len(got) > 255 || !utf8.ValidString(got) || len(got) == 0 {
			t.Fatalf("invalid truncated chpl title: len=%d validUTF8=%v title=%q", len(got), utf8.ValidString(got), got)
		}
	})
}

func TestM4BCorruptChaptersFallbackToAPI(t *testing.T) {
	dir := t.TempDir()

	t.Run("short_wrapped_mdhd_uses_api_chapters", func(t *testing.T) {
		p1 := filepath.Join(dir, "wrapped_mdhd.m4b")
		// 1000 samples * 1024 / 44100 ~= 23.22s, while chapterDelta=10 gives 20ms (<50%).
		writeSynthPart(t, p1, synthPart{
			samples:      1000,
			sampleSize:   16,
			sampleDelta:  1024,
			sampleValue:  0x12,
			chapterTitle: []string{"Intro", "Lost Half"},
			chapterDelta: 10,
		})
		out := filepath.Join(dir, "api_recovered.m4b")
		res, err := M4B([]string{p1}, Metadata{
			ASIN:  "B000WRAP",
			Title: "Wrapped Chapter Dur",
			Chapters: []Chapter{
				{Start: 0, Title: "API One"},
				{Start: 8, Title: "API Two"},
				{Start: 16, Title: "API Three"},
			},
		}, out)
		if err != nil {
			t.Fatalf("M4B: %v", err)
		}
		if res.Chapters != 3 {
			t.Fatalf("res.Chapters = %d, want 3", res.Chapters)
		}
		f, err := os.Open(out)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		mp4f, err := mp4.DecodeFile(f)
		if err != nil {
			t.Fatalf("DecodeFile: %v", err)
		}
		var text *mp4.TrakBox
		for _, trak := range mp4f.Moov.Traks {
			if trak.Mdia != nil && trak.Mdia.Hdlr != nil && trak.Mdia.Hdlr.HandlerType == "text" {
				text = trak
			}
		}
		if text == nil {
			t.Fatal("missing text track")
		}
		data, err := mp4f.ReadSampleData(text, 1, 3, f, nil)
		if err != nil {
			t.Fatalf("ReadSampleData: %v", err)
		}
		if !bytes.Contains(data, []byte("API One")) || !bytes.Contains(data, []byte("API Three")) {
			t.Fatalf("expected API chapters in text track, got %q", data)
		}
	})

	t.Run("invalid_utf8_chapter_bytes_replaced", func(t *testing.T) {
		p1 := filepath.Join(dir, "garbage_ch.m4b")
		writeSynthPart(t, p1, synthPart{
			samples:      80,
			sampleSize:   16,
			sampleDelta:  1024,
			sampleValue:  0x21,
			chapterTitle: []string{"AAAA", "BBBB"},
			chapterDelta: 900,
		})
		// Replace first chapter's 4 bytes ("AAAA") in mdat with invalid UTF-8 + control bytes.
		raw, err := os.ReadFile(p1)
		if err != nil {
			t.Fatal(err)
		}
		idx := bytes.Index(raw, []byte{0x00, 0x04, 'A', 'A', 'A', 'A'})
		if idx < 0 {
			t.Fatal("could not find chapter sample marker")
		}
		copy(raw[idx+2:idx+6], []byte{0xff, 0xfe, 0x01, 0x02})
		if err := os.WriteFile(p1, raw, 0o644); err != nil {
			t.Fatal(err)
		}

		// With API chapters: prefers API chapters.
		outAPI := filepath.Join(dir, "garbage_api.m4b")
		if _, err := M4B([]string{p1}, Metadata{
			ASIN:     "B000GARB",
			Title:    "Garbage Fixed",
			Chapters: []Chapter{{Start: 0, Title: "Clean Chapter 1"}},
		}, outAPI); err != nil {
			t.Fatalf("M4B with API chapters: %v", err)
		}
		f, err := os.Open(outAPI)
		if err != nil {
			t.Fatal(err)
		}
		mp4f, err := mp4.DecodeFile(f)
		f.Close()
		if err != nil {
			t.Fatalf("DecodeFile(api): %v", err)
		}
		chpl := findChpl(mp4f.Moov)
		if chpl == nil || len(chpl.Chapters) != 1 || chpl.Chapters[0].Title != "Clean Chapter 1" {
			t.Fatalf("expected API chapter fallback, got %+v", chpl)
		}

		// Without API chapters: sanitizes bad sample instead of emitting garbage bytes.
		outOffline := filepath.Join(dir, "garbage_offline.m4b")
		if _, err := M4B([]string{p1}, Metadata{ASIN: "B000GARB2", Title: "Offline Fallback"}, outOffline); err != nil {
			t.Fatalf("M4B offline fallback: %v", err)
		}
		f2, err := os.Open(outOffline)
		if err != nil {
			t.Fatal(err)
		}
		defer f2.Close()
		mp4f2, err := mp4.DecodeFile(f2)
		if err != nil {
			t.Fatalf("DecodeFile(offline): %v", err)
		}
		chpl2 := findChpl(mp4f2.Moov)
		if chpl2 == nil || len(chpl2.Chapters) != 2 || chpl2.Chapters[0].Title != "Chapter 1" || chpl2.Chapters[1].Title != "BBBB" {
			t.Fatalf("unexpected sanitized offline chapters: %+v", chpl2)
		}
	})
}

func TestM4BMultiChunkAudioAndSanitizedStsd(t *testing.T) {
	dir := t.TempDir()
	p1 := filepath.Join(dir, "chunk1.m4b")
	p2 := filepath.Join(dir, "chunk2.m4b")
	writeSynthPart(t, p1, synthPart{
		samples:        1500,
		sampleSize:     16,
		sampleDelta:    1024,
		sampleValue:    0x11,
		chapterTitle:   []string{"One"},
		chapterDelta:   34829,
		injectFreeInSE: true,
	})
	writeSynthPart(t, p2, synthPart{
		samples:      1000,
		sampleSize:   24,
		sampleDelta:  1024,
		sampleValue:  0x22,
		chapterTitle: []string{"Two"},
		chapterDelta: 23219,
	})

	out := filepath.Join(dir, "chunked.m4b")
	if _, err := M4B([]string{p1, p2}, Metadata{ASIN: "B000CHUNK", Title: "Chunked"}, out); err != nil {
		t.Fatalf("M4B: %v", err)
	}

	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	mp4f, err := mp4.DecodeFile(f)
	if err != nil {
		t.Fatalf("DecodeFile: %v", err)
	}
	var audio *mp4.TrakBox
	for _, trak := range mp4f.Moov.Traks {
		if trak.Mdia != nil && trak.Mdia.Hdlr != nil && trak.Mdia.Hdlr.HandlerType == "soun" {
			audio = trak
		}
	}
	if audio == nil {
		t.Fatal("missing audio track")
	}
	stbl := audio.Mdia.Minf.Stbl
	if stbl.Co64 == nil || len(stbl.Co64.ChunkOffset) != 3 {
		t.Fatalf("co64 chunks = %v, want 3 chunks", stbl.Co64)
	}
	if len(stbl.Stsc.Entries) != 2 ||
		stbl.Stsc.Entries[0].FirstChunk != 1 || stbl.Stsc.Entries[0].SamplesPerChunk != audioChunkSamples ||
		stbl.Stsc.Entries[1].FirstChunk != 3 || stbl.Stsc.Entries[1].SamplesPerChunk != 452 {
		t.Fatalf("unexpected stsc entries: %+v", stbl.Stsc.Entries)
	}
	for _, c := range stbl.Stsd.Children {
		if ase, ok := c.(*mp4.AudioSampleEntryBox); ok {
			if ase.Sinf != nil {
				t.Fatal("expected nil Sinf after sanitizeAudioStsd")
			}
			for _, sc := range ase.Children {
				if typ := sc.Type(); typ == "free" || typ == "adrm" || typ == "aabd" || typ == "sinf" {
					t.Fatalf("unexpected leftover %q box inside mp4a", typ)
				}
			}
		}
	}

	got, err := mp4f.ReadSampleData(audio, 1, 2500, f, nil)
	if err != nil {
		t.Fatalf("ReadSampleData: %v", err)
	}
	want := append(bytes.Repeat([]byte{0x11}, 1500*16), bytes.Repeat([]byte{0x22}, 1000*24)...)
	if !bytes.Equal(got, want) {
		t.Fatalf("multi-chunk audio sample bytes mismatch (got %d bytes, want %d)", len(got), len(want))
	}
}

func findChpl(moov *mp4.MoovBox) *mp4.ChplBox {
	udta := findUdta(moov)
	if udta == nil {
		return nil
	}
	for _, child := range udta.Children {
		if c, ok := child.(*mp4.ChplBox); ok {
			return c
		}
	}
	return nil
}
