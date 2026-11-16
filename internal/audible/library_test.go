package audible

import "testing"

func TestPickAAXCodec(t *testing.T) {
	item := LibraryItem{AvailableCodecs: []Codec{
		{Name: "aax_22_32", EnhancedCodec: "LC_32_22050_stereo"},
		{Name: "aax_22_64", EnhancedCodec: "LC_64_22050_stereo"},
		{Name: "aax_44_64", EnhancedCodec: "LC_64_44100_stereo"},
		{Name: "aax_44_128", EnhancedCodec: "LC_128_44100_stereo"},
		{Name: "mp4_44_128", EnhancedCodec: "LC_128_44100_stereo"},
	}}
	name, enhanced, ok := PickAAXCodec(item)
	if !ok {
		t.Fatal("expected an AAX codec")
	}
	if name != "AAX_44_128" || enhanced != "LC_128_44100_stereo" {
		t.Fatalf("got %q / %q", name, enhanced)
	}
}

func TestPickAAXCodecNone(t *testing.T) {
	item := LibraryItem{AvailableCodecs: []Codec{
		{Name: "mp4_44_128", EnhancedCodec: "LC_128_44100_stereo"},
	}}
	if _, _, ok := PickAAXCodec(item); ok {
		t.Fatal("expected no AAX codec")
	}
}
