package merge

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/Eyevinn/mp4ff/mp4"
)

// synthPart describes a tiny, deterministic M4B part: an AAC-looking audio
// track plus a QuickTime text chapter track. The sample bytes are not real AAC
// (the test never decodes them); the point is to exercise the box/sample-table
// rewrite in M4B.
type synthPart struct {
	samples      int
	sampleSize   uint32
	sampleDelta  uint32
	sampleValue  byte
	chapterTitle []string
	chapterDelta uint32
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
	audioStsd.AddChild(mp4.CreateAudioSampleEntryBox("mp4a", 2, 16, audioTimescale, mp4.CreateEsdsBox([]byte{0x12, 0x10})))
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
