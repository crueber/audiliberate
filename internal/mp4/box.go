// Package mp4 implements just enough ISO BMFF / QuickTime parsing and
// rewriting for the Audible AAX/AAXC -> M4B path.
package mp4

import (
	"encoding/binary"
	"fmt"
)

// Box is one ISO BMFF box in a parsed tree.
type Box struct {
	Type     string
	Offset   int64
	Size     int64
	Header   int64
	Children []*Box
}

// End returns the exclusive end offset of the box.
func (b *Box) End() int64 { return b.Offset + b.Size }

// Payload returns the box payload (everything after the box header).
func (b *Box) Payload(data []byte) []byte {
	return data[b.Offset+b.Header : b.Offset+b.Size]
}

// Find returns the first descendant (or self) with the given type.
func (b *Box) Find(typ string) *Box {
	if b.Type == typ {
		return b
	}
	for _, c := range b.Children {
		if got := c.Find(typ); got != nil {
			return got
		}
	}
	return nil
}

// FindAll returns every descendant (or self) with the given type.
func (b *Box) FindAll(typ string) []*Box {
	var out []*Box
	if b.Type == typ {
		out = append(out, b)
	}
	for _, c := range b.Children {
		out = append(out, c.FindAll(typ)...)
	}
	return out
}

// HandlerType returns the mdia/hdlr handler type ("soun", "text", ...).
func (b *Box) HandlerType(data []byte) string {
	if b.Type != "hdlr" || b.Size < b.Header+12 {
		return ""
	}
	return string(data[b.Offset+b.Header+8 : b.Offset+b.Header+12])
}

var containers = map[string]bool{
	"moov": true, "trak": true, "mdia": true, "minf": true,
	"stbl": true, "udta": true, "dinf": true, "edts": true,
	"tref": true, "gmhd": true, "ilst": true, "mvex": true,
	"moof": true, "traf": true, "mfra": true, "wave": true,
	"sinf": true, "schi": true,
}

// childOffset returns how many bytes of a container payload precede its
// child boxes.
func childOffset(typ string) int64 {
	switch typ {
	case "meta":
		return 4 // version/flags
	case "stsd":
		return 8 // version/flags + entry count
	case "aavd", "mp4a", "enca", "ec-3", "ac-4", "ac-3", "opus", "flac", "alac", "avc1", "hvc1":
		return 28 // audio/video sample entry fixed fields
	default:
		return 0
	}
}

const maxBoxDepth = 32

// Parse parses the top-level boxes in data.
func Parse(data []byte) ([]*Box, error) {
	return parseBoxes(data, 0, int64(len(data)), 0)
}

func parseBoxes(data []byte, start, end int64, depth int) ([]*Box, error) {
	if depth > maxBoxDepth {
		return nil, fmt.Errorf("mp4: box nesting exceeds %d levels", maxBoxDepth)
	}
	var out []*Box
	for off := start; off+8 <= end; {
		size := int64(binary.BigEndian.Uint32(data[off : off+4]))
		typ := string(data[off+4 : off+8])
		header := int64(8)
		if size == 1 {
			if off+16 > end {
				return nil, fmt.Errorf("mp4: truncated 64-bit box at %d", off)
			}
			u := binary.BigEndian.Uint64(data[off+8 : off+16])
			if u > uint64(end-off) {
				return nil, fmt.Errorf("mp4: bad 64-bit box %q at %d (size %d, avail %d)", typ, off, u, end-off)
			}
			size = int64(u)
			header = 16
		} else if size == 0 {
			size = end - off
		}
		if size < header || size > end-off {
			return nil, fmt.Errorf("mp4: bad box %q at %d (size %d, end %d)", typ, off, size, end)
		}

		b := &Box{Type: typ, Offset: off, Size: size, Header: header}
		childStart := off + header + childOffset(typ)
		if containers[typ] || childOffset(typ) != 0 {
			if childStart < off+size {
				children, err := parseBoxes(data, childStart, off+size, depth+1)
				if err != nil {
					return nil, err
				}
				b.Children = children
			}
		}
		out = append(out, b)
		off += size
	}
	return out, nil
}

// BoxChildren parses the children of a box even when its type is not a known
// container (e.g. iTunes metadata items such as ©nam or covr).
func BoxChildren(data []byte, b *Box) ([]*Box, error) {
	if b == nil {
		return nil, nil
	}
	return parseBoxes(data, b.Offset+b.Header, b.End(), 0)
}

// Top returns the first top-level box with the given type.
func Top(boxes []*Box, typ string) *Box {
	for _, b := range boxes {
		if b.Type == typ {
			return b
		}
	}
	return nil
}

// Track returns the first trak whose handler type matches handler.
func Track(moov *Box, data []byte, handler string) *Box {
	if moov == nil {
		return nil
	}
	for _, b := range moov.Children {
		if b.Type != "trak" {
			continue
		}
		if h := b.Find("hdlr"); h != nil && h.HandlerType(data) == handler {
			return b
		}
	}
	return nil
}
