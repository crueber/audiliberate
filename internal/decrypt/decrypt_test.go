package decrypt

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"audiliberate/internal/mp4"
)

func mkBox(typ string, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(out[:4], uint32(len(out)))
	copy(out[4:8], typ)
	copy(out[8:], payload)
	return out
}

func buildFullBox(typ string, version byte, flags uint32, rest []byte) []byte {
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(version)<<24|(flags&0xffffff))
	return mkBox(typ, append(hdr[:], rest...))
}

func buildStreamingFixture(t *testing.T, moovAfterMdat bool, entryType, frmaType string, key, iv, plainSample []byte) []byte {
	t.Helper()

	ftyp := mkBox("ftyp", append([]byte("aaxc\x00\x00\x02\x00"), []byte("aaxciso2mp42")...))

	const samplesCount = 3
	// Audio sample entry fixed fields (28 bytes) + optional sinf/frma
	var entryPayload []byte
	entryPayload = make([]byte, 28)
	binary.BigEndian.PutUint16(entryPayload[6:8], 1) // data_reference_index
	if frmaType != "" {
		frma := mkBox("frma", []byte(frmaType))
		sinf := mkBox("sinf", frma)
		entryPayload = append(entryPayload, sinf...)
	}
	entry := mkBox(entryType, entryPayload)
	var stsdHead [4]byte
	binary.BigEndian.PutUint32(stsdHead[:], 1)
	stsd := buildFullBox("stsd", 0, 0, append(stsdHead[:], entry...))

	var sttsBody [12]byte
	binary.BigEndian.PutUint32(sttsBody[0:4], 1)
	binary.BigEndian.PutUint32(sttsBody[4:8], samplesCount)
	binary.BigEndian.PutUint32(sttsBody[8:12], 1024)
	stts := buildFullBox("stts", 0, 0, sttsBody[:])

	var stscBody [16]byte
	binary.BigEndian.PutUint32(stscBody[0:4], 1)
	binary.BigEndian.PutUint32(stscBody[4:8], 1)
	binary.BigEndian.PutUint32(stscBody[8:12], samplesCount)
	binary.BigEndian.PutUint32(stscBody[12:16], 1)
	stsc := buildFullBox("stsc", 0, 0, stscBody[:])

	var stszBody [8]byte
	binary.BigEndian.PutUint32(stszBody[0:4], uint32(len(plainSample)))
	binary.BigEndian.PutUint32(stszBody[4:8], samplesCount)
	stsz := buildFullBox("stsz", 0, 0, stszBody[:])

	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	var mdatPayload []byte
	for i := 0; i < samplesCount; i++ {
		enc := append([]byte(nil), plainSample...)
		n := (len(enc) / 16) * 16
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(enc[:n], enc[:n])
		mdatPayload = append(mdatPayload, enc...)
	}
	mdat := mkBox("mdat", mdatPayload)

	buildMoov := func(chunkOffset uint32) []byte {
		var stcoBody [8]byte
		binary.BigEndian.PutUint32(stcoBody[0:4], 1)
		binary.BigEndian.PutUint32(stcoBody[4:8], chunkOffset)
		stco := buildFullBox("stco", 0, 0, stcoBody[:])

		stbl := mkBox("stbl", bytes.Join([][]byte{stsd, stts, stsc, stsz, stco}, nil))
		minf := mkBox("minf", stbl)
		var hdlrBody [16]byte
		copy(hdlrBody[4:8], "soun")
		hdlr := buildFullBox("hdlr", 0, 0, hdlrBody[:])
		var mdhdBody [16]byte
		binary.BigEndian.PutUint32(mdhdBody[8:12], 44100)
		binary.BigEndian.PutUint32(mdhdBody[12:16], 44100)
		mdhd := buildFullBox("mdhd", 0, 0, mdhdBody[:])
		mdia := mkBox("mdia", bytes.Join([][]byte{mdhd, hdlr, minf}, nil))
		trak := mkBox("trak", mdia)
		var mvhdBody [16]byte
		binary.BigEndian.PutUint32(mvhdBody[8:12], 1000)
		binary.BigEndian.PutUint32(mvhdBody[12:16], 1000)
		mvhd := buildFullBox("mvhd", 0, 0, mvhdBody[:])
		return mkBox("moov", append(mvhd, trak...))
	}

	if moovAfterMdat {
		chunkOff := uint32(len(ftyp) + 8)
		moov := buildMoov(chunkOff)
		return bytes.Join([][]byte{ftyp, mdat, moov}, nil)
	}
	placeholder := buildMoov(0)
	moov := buildMoov(uint32(len(ftyp) + len(placeholder) + 8))
	return bytes.Join([][]byte{ftyp, moov, mdat}, nil)
}

func TestStreamingDecryptBothMoovOrdersAndNonAACCodec(t *testing.T) {
	key := []byte("0123456789abcdef")
	iv := []byte("fedcba9876543210")
	// 38 bytes: tests 2 AES blocks (32 bytes) + 6 unencrypted trailing bytes.
	plainSample := append(bytes.Repeat([]byte{0x5a}, 32), []byte("TRAIL!")...)

	for _, tc := range []struct {
		name          string
		moovAfterMdat bool
		entryType     string
		frmaType      string
		wantAudioType string
	}{
		{"moov_first_aavd", false, "aavd", "", "mp4a"},
		{"moov_last_ec3", true, "enca", "ec-3", "ec-3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			inPath := filepath.Join(dir, "in.aaxc")
			outPath := filepath.Join(dir, "out.m4b")
			raw := buildStreamingFixture(t, tc.moovAfterMdat, tc.entryType, tc.frmaType, key, iv, plainSample)
			if err := os.WriteFile(inPath, raw, 0o644); err != nil {
				t.Fatal(err)
			}

			res, err := File(inPath, outPath, AAXC, nil, key, iv)
			if err != nil {
				t.Fatal(err)
			}
			if res.AudioType != tc.wantAudioType || res.Samples != 3 || res.Brand != "M4B " {
				t.Fatalf("unexpected result: %+v", res)
			}

			out, err := os.ReadFile(outPath)
			if err != nil {
				t.Fatal(err)
			}
			boxes, err := mp4.Parse(out)
			if err != nil {
				t.Fatal(err)
			}
			moov := mp4.Top(boxes, "moov")
			audio := mp4.Track(moov, out, "soun")
			stsd := audio.Find("stsd")
			if stsd.Children[0].Type != tc.wantAudioType {
				t.Fatalf("rewritten sample entry=%q, want %q", stsd.Children[0].Type, tc.wantAudioType)
			}
			samples, err := mp4.Samples(out, audio.Find("stbl"))
			if err != nil {
				t.Fatal(err)
			}
			for i, s := range samples {
				got := out[s.Offset : s.Offset+s.Size]
				if !bytes.Equal(got, plainSample) {
					t.Fatalf("sample %d mismatch: got %x want %x", i, got, plainSample)
				}
			}
		})
	}
}
