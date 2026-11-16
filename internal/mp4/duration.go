package mp4

import (
	"encoding/binary"
	"fmt"
)

// Duration returns the movie duration in seconds from mvhd.
func Duration(data []byte, mvhd *Box) (float64, error) {
	if mvhd == nil || mvhd.Type != "mvhd" {
		return 0, fmt.Errorf("mp4: no mvhd")
	}
	off := mvhd.Offset + mvhd.Header
	if off+4 > int64(len(data)) {
		return 0, fmt.Errorf("mp4: mvhd truncated")
	}
	version := data[off]
	var timescale uint32
	var duration uint64
	switch version {
	case 0:
		if off+20 > int64(len(data)) {
			return 0, fmt.Errorf("mp4: mvhd v0 truncated")
		}
		timescale = binary.BigEndian.Uint32(data[off+12 : off+16])
		duration = uint64(binary.BigEndian.Uint32(data[off+16 : off+20]))
	case 1:
		if off+32 > int64(len(data)) {
			return 0, fmt.Errorf("mp4: mvhd v1 truncated")
		}
		timescale = binary.BigEndian.Uint32(data[off+20 : off+24])
		duration = binary.BigEndian.Uint64(data[off+24 : off+32])
	default:
		return 0, fmt.Errorf("mp4: mvhd version %d", version)
	}
	if timescale == 0 {
		return 0, fmt.Errorf("mp4: mvhd timescale is zero")
	}
	return float64(duration) / float64(timescale), nil
}
