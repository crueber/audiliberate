package mp4

import (
	"encoding/binary"
	"testing"
)

func buildBox(typ string, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(out[:4], uint32(len(out)))
	copy(out[4:8], typ)
	copy(out[8:], payload)
	return out
}

func TestSampleTablesRejectOversizedCounts(t *testing.T) {
	t.Run("stsz", func(t *testing.T) {
		p := make([]byte, 12)
		binary.BigEndian.PutUint32(p[8:12], 0x7fffffff)
		data := buildBox("stsz", p)
		boxes, err := Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sampleSizes(data, boxes[0]); err == nil {
			t.Fatal("expected error for truncated stsz count")
		}
	})

	t.Run("stsz_const", func(t *testing.T) {
		p := make([]byte, 12)
		binary.BigEndian.PutUint32(p[4:8], 100)
		binary.BigEndian.PutUint32(p[8:12], 0x7fffffff)
		data := buildBox("stsz", p)
		boxes, err := Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := sampleSizes(data, boxes[0]); err == nil {
			t.Fatal("expected error for huge const stsz count")
		}
	})

	t.Run("stco", func(t *testing.T) {
		p := make([]byte, 8)
		binary.BigEndian.PutUint32(p[4:8], 0x7fffffff)
		data := buildBox("stco", p)
		boxes, err := Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := chunkOffsets(data, boxes[0], nil); err == nil {
			t.Fatal("expected error for truncated stco count")
		}
	})

	t.Run("stsc", func(t *testing.T) {
		p := make([]byte, 8)
		binary.BigEndian.PutUint32(p[4:8], 0x7fffffff)
		data := buildBox("stsc", p)
		boxes, err := Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := stscEntries(data, boxes[0]); err == nil {
			t.Fatal("expected error for truncated stsc count")
		}
	})
}
