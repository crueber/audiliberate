package mp4

import (
	"encoding/binary"
	"fmt"
)

// Sample is one audio sample's absolute file offset and byte length.
type Sample struct {
	Offset int64
	Size   int64
}

func be32(data []byte, off int64) (uint32, error) {
	if off < 0 || off+4 > int64(len(data)) {
		return 0, fmt.Errorf("mp4: read past end at %d", off)
	}
	return binary.BigEndian.Uint32(data[off : off+4]), nil
}

func be64(data []byte, off int64) (uint64, error) {
	if off < 0 || off+8 > int64(len(data)) {
		return 0, fmt.Errorf("mp4: read past end at %d", off)
	}
	return binary.BigEndian.Uint64(data[off : off+8]), nil
}

// Samples walks stbl (stsz + stsc + stco/co64) and returns the absolute
// location of every sample in the file.
func Samples(data []byte, stbl *Box) ([]Sample, error) {
	if stbl == nil {
		return nil, fmt.Errorf("mp4: no stbl")
	}

	stsz := stbl.Find("stsz")
	stco := stbl.Find("stco")
	co64 := stbl.Find("co64")
	stsc := stbl.Find("stsc")
	if stsz == nil || stsc == nil || (stco == nil && co64 == nil) {
		return nil, fmt.Errorf("mp4: missing stsz/stsc/stco")
	}

	sizes, err := sampleSizes(data, stsz)
	if err != nil {
		return nil, err
	}
	chunks, err := chunkOffsets(data, stco, co64)
	if err != nil {
		return nil, err
	}
	entries, err := stscEntries(data, stsc)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("mp4: empty stsc")
	}

	var out []Sample
	si := 0
	for ci, chunkOff := range chunks {
		chunkNo := uint32(ci + 1) // stsc chunks are 1-based
		perChunk := entries[0].samplesPerChunk
		for _, e := range entries {
			if e.firstChunk <= chunkNo {
				perChunk = e.samplesPerChunk
			}
		}
		off := int64(chunkOff)
		for j := uint32(0); j < perChunk && si < len(sizes); j++ {
			size := int64(sizes[si])
			out = append(out, Sample{Offset: off, Size: size})
			off += size
			si++
		}
		if si == len(sizes) {
			break
		}
	}
	if si != len(sizes) {
		return nil, fmt.Errorf("mp4: stsc/stco cover %d of %d samples", si, len(sizes))
	}
	return out, nil
}

// SampleCount returns the stsz sample count without reading the table.
func SampleCount(data []byte, stbl *Box) int {
	stsz := stbl.Find("stsz")
	if stsz == nil {
		return 0
	}
	v, err := be32(data, stsz.Offset+stsz.Header+8)
	if err != nil {
		return 0
	}
	return int(v)
}

const maxConstSamples = 50_000_000

func boundedEnd(data []byte, b *Box) int64 {
	end := b.Offset + b.Size
	if end > int64(len(data)) {
		end = int64(len(data))
	}
	return end
}

func sampleSizes(data []byte, stsz *Box) ([]uint32, error) {
	off := stsz.Offset + stsz.Header
	constSize, err := be32(data, off+4)
	if err != nil {
		return nil, err
	}
	count, err := be32(data, off+8)
	if err != nil {
		return nil, err
	}
	if constSize != 0 {
		if count > maxConstSamples {
			return nil, fmt.Errorf("mp4: stsz count %d exceeds limit", count)
		}
		sizes := make([]uint32, count)
		for i := range sizes {
			sizes[i] = constSize
		}
		return sizes, nil
	}
	avail := boundedEnd(data, stsz) - (off + 12)
	if avail < 0 || int64(count) > avail/4 {
		return nil, fmt.Errorf("mp4: stsz count %d exceeds box bounds (%d bytes)", count, avail)
	}
	sizes := make([]uint32, count)
	for i := uint32(0); i < count; i++ {
		v, err := be32(data, off+12+int64(i)*4)
		if err != nil {
			return nil, err
		}
		sizes[i] = v
	}
	return sizes, nil
}

func chunkOffsets(data []byte, stco, co64 *Box) ([]uint64, error) {
	b := stco
	wide := false
	if b == nil {
		b = co64
		wide = true
	}
	off := b.Offset + b.Header
	count, err := be32(data, off+4)
	if err != nil {
		return nil, err
	}
	entrySize := int64(4)
	if wide {
		entrySize = 8
	}
	avail := boundedEnd(data, b) - (off + 8)
	if avail < 0 || int64(count) > avail/entrySize {
		return nil, fmt.Errorf("mp4: chunk table count %d exceeds box bounds (%d bytes)", count, avail)
	}
	out := make([]uint64, count)
	for i := uint32(0); i < count; i++ {
		if wide {
			v, err := be64(data, off+8+int64(i)*8)
			if err != nil {
				return nil, err
			}
			out[i] = v
		} else {
			v, err := be32(data, off+8+int64(i)*4)
			if err != nil {
				return nil, err
			}
			out[i] = uint64(v)
		}
	}
	return out, nil
}

type stscEntry struct {
	firstChunk      uint32
	samplesPerChunk uint32
}

func stscEntries(data []byte, stsc *Box) ([]stscEntry, error) {
	off := stsc.Offset + stsc.Header
	count, err := be32(data, off+4)
	if err != nil {
		return nil, err
	}
	avail := boundedEnd(data, stsc) - (off + 8)
	if avail < 0 || int64(count) > avail/12 {
		return nil, fmt.Errorf("mp4: stsc count %d exceeds box bounds (%d bytes)", count, avail)
	}
	out := make([]stscEntry, 0, count)
	for i := uint32(0); i < count; i++ {
		base := off + 8 + int64(i)*12
		first, err := be32(data, base)
		if err != nil {
			return nil, err
		}
		per, err := be32(data, base+4)
		if err != nil {
			return nil, err
		}
		out = append(out, stscEntry{firstChunk: first, samplesPerChunk: per})
	}
	return out, nil
}
