package mp4

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
)

const maxMoovSize = 128 << 20 // 128 MiB guard against corrupted moov headers

// TopLevelBox describes a top-level ISO BMFF box's byte range inside a file.
type TopLevelBox struct {
	Type   string
	Offset int64
	Size   int64
	Header int64
}

// ScanTopLevel walks top-level boxes without reading media payloads into RAM.
func ScanTopLevel(r io.ReaderAt, size int64) ([]TopLevelBox, error) {
	var out []TopLevelBox
	var off int64
	for off+8 <= size {
		var hdr [16]byte
		if _, err := r.ReadAt(hdr[:8], off); err != nil {
			return nil, err
		}
		boxSize := int64(binary.BigEndian.Uint32(hdr[:4]))
		typ := string(hdr[4:8])
		header := int64(8)
		if boxSize == 1 {
			if off+16 > size {
				return nil, fmt.Errorf("mp4: truncated 64-bit box")
			}
			if _, err := r.ReadAt(hdr[8:16], off+8); err != nil {
				return nil, err
			}
			u := binary.BigEndian.Uint64(hdr[8:16])
			if u > uint64(size-off) {
				return nil, fmt.Errorf("mp4: bad top-level 64-bit box %q at %d", typ, off)
			}
			boxSize = int64(u)
			header = 16
		} else if boxSize == 0 {
			boxSize = size - off
		}
		if boxSize < header || boxSize > size-off {
			return nil, fmt.Errorf("mp4: bad top-level box %q at %d", typ, off)
		}
		out = append(out, TopLevelBox{Type: typ, Offset: off, Size: boxSize, Header: header})
		off += boxSize
	}
	return out, nil
}

// ReadBox reads one top-level box up to maxBytes.
func ReadBox(r io.ReaderAt, b TopLevelBox, maxBytes int64) ([]byte, error) {
	if b.Size < 0 || b.Size > maxBytes {
		return nil, fmt.Errorf("mp4: %s box too large (%d bytes)", b.Type, b.Size)
	}
	buf := make([]byte, b.Size)
	if _, err := r.ReadAt(buf, b.Offset); err != nil {
		return nil, err
	}
	return buf, nil
}

// ReadMoov reads only the moov box from a file. This keeps reconciliation
// cheap even for multi-gigabyte M4Bs.
func ReadMoov(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	boxes, err := ScanTopLevel(f, fi.Size())
	if err != nil {
		return nil, err
	}
	for _, b := range boxes {
		if b.Type == "moov" {
			return ReadBox(f, b, maxMoovSize)
		}
	}
	return nil, fmt.Errorf("mp4: no moov found")
}

// Info is the cheap metadata used by reconciliation.
type Info struct {
	Duration float64
	Samples  int
	Chapters int
	HasCover bool
	Tags     map[string]string
	Bytes    int64
}

// ReadInfo reads moov only and extracts structural metadata + tags.
func ReadInfo(path string) (*Info, error) {
	moov, err := ReadMoov(path)
	if err != nil {
		return nil, err
	}
	boxes, err := Parse(moov)
	if err != nil {
		return nil, err
	}
	root := Top(boxes, "moov")
	if root == nil {
		return nil, fmt.Errorf("mp4: no moov")
	}
	info := &Info{Tags: map[string]string{}}
	if dur, err := Duration(moov, root.Find("mvhd")); err == nil {
		info.Duration = dur
	}
	if audio := Track(root, moov, "soun"); audio != nil {
		if stbl := audio.Find("stbl"); stbl != nil {
			info.Samples = SampleCount(moov, stbl)
		}
	}
	if text := Track(root, moov, "text"); text != nil {
		if stbl := text.Find("stbl"); stbl != nil {
			info.Chapters = SampleCount(moov, stbl)
		}
	}
	info.HasCover = root.Find("covr") != nil
	info.Tags = readTags(root, moov)
	if fi, err := os.Stat(path); err == nil {
		info.Bytes = fi.Size()
	}
	return info, nil
}

// Tags returns iTunes ilst tags from a parsed moov.
func Tags(moov *Box, data []byte) map[string]string {
	return readTags(moov, data)
}

// readTags extracts iTunes ilst tags, including custom ---- atoms.
func readTags(moov *Box, data []byte) map[string]string {
	out := map[string]string{}
	ilst := moov.Find("ilst")
	if ilst == nil {
		return out
	}
	for _, item := range ilst.Children {
		typ := item.Type
		children, err := BoxChildren(data, item)
		if err != nil {
			continue
		}
		var dataBox, meanBox, nameBox *Box
		for _, c := range children {
			switch c.Type {
			case "data":
				dataBox = c
			case "mean":
				meanBox = c
			case "name":
				nameBox = c
			}
		}
		if dataBox == nil {
			if typ == "covr" {
				out["cover"] = "1"
			}
			continue
		}
		val := dataValue(dataBox.Payload(data))
		if typ == "----" {
			name := ""
			mean := ""
			if meanBox != nil {
				p := meanBox.Payload(data)
				if len(p) > 4 {
					mean = string(p[4:])
				}
			}
			if nameBox != nil {
				p := nameBox.Payload(data)
				if len(p) > 4 {
					name = string(p[4:])
				}
			}
			if mean != "" && name != "" {
				out[mean+":"+name] = val
			} else if name != "" {
				out[name] = val
			}
			continue
		}
		if typ == "covr" {
			out["cover"] = "1"
			continue
		}
		out[typ] = val
	}
	return out
}

func dataValue(p []byte) string {
	// data: 4-byte type/flags, 4-byte locale, payload.
	if len(p) <= 8 {
		return ""
	}
	return string(p[8:])
}
