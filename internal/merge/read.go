package merge

import (
	"encoding/binary"
	"fmt"
	"os"

	"github.com/Eyevinn/mp4ff/mp4"
)

type part struct {
	path string
	file *os.File
	f    *mp4.File

	audio      *mp4.TrakBox
	stbl       *mp4.StblBox
	samples    []mp4.Sample
	duration   float64
	timescale  uint32
	audioBytes uint64

	chapter       *mp4.TrakBox
	chapterStbl   *mp4.StblBox
	chapterTitles []string
	chapterDurs   []uint32
	chapterScale  uint32
	chapterBytes  []byte

	cover     []byte
	coverType uint32
	tags      map[string]string
}

func openPart(path string) (*part, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	mp4f, err := mp4.DecodeFile(f, mp4.WithDecodeMode(mp4.DecModeLazyMdat))
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("merge: %s: %w", path, err)
	}
	p := &part{path: path, file: f, f: mp4f, tags: readTags(mp4f.Moov)}
	if mp4f.Moov == nil || mp4f.Moov.Mvhd == nil {
		f.Close()
		return nil, fmt.Errorf("merge: %s: no moov/mvhd", path)
	}
	if mp4f.Moov.Mvhd.Timescale > 0 {
		p.duration = float64(mp4f.Moov.Mvhd.Duration) / float64(mp4f.Moov.Mvhd.Timescale)
	}
	for _, trak := range mp4f.Moov.Traks {
		if trak.Mdia == nil || trak.Mdia.Hdlr == nil {
			continue
		}
		switch trak.Mdia.Hdlr.HandlerType {
		case "soun":
			if p.audio == nil {
				p.audio = trak
			}
		case "text":
			if p.chapter == nil {
				p.chapter = trak
			}
		}
	}
	if p.audio == nil || p.audio.Mdia == nil || p.audio.Mdia.Minf == nil || p.audio.Mdia.Minf.Stbl == nil {
		f.Close()
		return nil, fmt.Errorf("merge: %s: no audio track", path)
	}
	p.stbl = p.audio.Mdia.Minf.Stbl
	p.timescale = p.audio.Mdia.Mdhd.Timescale
	n := int(p.stbl.Stsz.GetNrSamples())
	if n == 0 {
		f.Close()
		return nil, fmt.Errorf("merge: %s: no audio samples", path)
	}
	if p.stbl.Stts == nil {
		p.samples, err = p.audio.GetSampleData(1, uint32(n))
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("merge: %s: %w", path, err)
		}
	}
	for i := 1; i <= n; i++ {
		p.audioBytes += uint64(p.stbl.Stsz.GetSampleSize(i))
	}

	if p.chapter != nil && p.chapter.Mdia != nil && p.chapter.Mdia.Minf != nil && p.chapter.Mdia.Minf.Stbl != nil {
		p.chapterStbl = p.chapter.Mdia.Minf.Stbl
		p.chapterScale = p.chapter.Mdia.Mdhd.Timescale
		cn := int(p.chapterStbl.Stsz.GetNrSamples())
		if cn > 0 {
			for i := 1; i <= cn; i++ {
				p.chapterDurs = append(p.chapterDurs, p.chapterStbl.Stts.GetDur(uint32(i)))
			}
			data, err := mp4f.ReadSampleData(p.chapter, 1, uint32(cn), f, nil)
			if err == nil {
				p.chapterBytes = data
				off := 0
				for i := 1; i <= cn; i++ {
					size := int(p.chapterStbl.Stsz.GetSampleSize(i))
					if off+size > len(data) {
						break
					}
					raw := data[off : off+size]
					off += size
					title := ""
					if len(raw) >= 2 {
						l := int(binary.BigEndian.Uint16(raw[:2]))
						if l > len(raw)-2 {
							l = len(raw) - 2
						}
						title = string(raw[2 : 2+l])
					}
					p.chapterTitles = append(p.chapterTitles, title)
				}
			}
		}
	}

	if udta := findUdta(mp4f.Moov); udta != nil {
		for _, child := range udta.Children {
			meta, ok := child.(*mp4.MetaBox)
			if !ok {
				continue
			}
			ilst := findIlst(meta)
			if ilst == nil {
				continue
			}
			for _, item := range ilst.Children {
				for _, d := range dataBoxes(item) {
					if item.Type() == "covr" {
						p.cover = append([]byte(nil), d.Data...)
						p.coverType = d.DataType & 0xFFFFFF
					}
				}
			}
		}
	}
	return p, nil
}

func (p *part) close() {
	if p.file != nil {
		p.file.Close()
	}
}

func readTags(moov *mp4.MoovBox) map[string]string {
	out := map[string]string{}
	udta := findUdta(moov)
	if udta == nil {
		return out
	}
	for _, child := range udta.Children {
		meta, ok := child.(*mp4.MetaBox)
		if !ok {
			continue
		}
		ilst := findIlst(meta)
		if ilst == nil {
			continue
		}
		for _, item := range ilst.Children {
			name := ""
			if n, ok := findName(item); ok {
				name = n.Name
			}
			for _, d := range dataBoxes(item) {
				if item.Type() == "covr" {
					out["cover"] = "1"
					continue
				}
				val := string(d.Data)
				if name != "" {
					out["com.audiliberate:"+name] = val
				} else {
					out[item.Type()] = val
				}
			}
		}
	}
	return out
}

func findUdta(moov *mp4.MoovBox) *mp4.UdtaBox {
	if moov == nil {
		return nil
	}
	for _, child := range moov.Children {
		if u, ok := child.(*mp4.UdtaBox); ok {
			return u
		}
	}
	return nil
}

func findIlst(meta *mp4.MetaBox) *mp4.IlstBox {
	if meta == nil {
		return nil
	}
	for _, child := range meta.Children {
		if i, ok := child.(*mp4.IlstBox); ok {
			return i
		}
	}
	return nil
}

func dataBoxes(item mp4.Box) []*mp4.DataBox {
	var out []*mp4.DataBox
	c, ok := item.(interface{ GetChildren() []mp4.Box })
	if !ok {
		return out
	}
	for _, ch := range c.GetChildren() {
		if d, ok := ch.(*mp4.DataBox); ok {
			out = append(out, d)
		}
	}
	return out
}

func findName(item mp4.Box) (*mp4.NameBox, bool) {
	c, ok := item.(interface{ GetChildren() []mp4.Box })
	if !ok {
		return nil, false
	}
	for _, ch := range c.GetChildren() {
		if n, ok := ch.(*mp4.NameBox); ok {
			return n, true
		}
	}
	return nil, false
}
