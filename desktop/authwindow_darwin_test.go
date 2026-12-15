//go:build darwin

package main

import (
	"testing"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

func TestDarwinAuthKitSetupAndStructLayout(t *testing.T) {
	if unsafe.Sizeof(nsRect{}) != 32 {
		t.Fatalf("sizeof(nsRect) = %d, want 32", unsafe.Sizeof(nsRect{}))
	}
	if unsafe.Sizeof(cgSize{}) != 16 {
		t.Fatalf("sizeof(cgSize) = %d, want 16", unsafe.Sizeof(cgSize{}))
	}
	if unsafe.Sizeof(cgPoint{}) != 16 {
		t.Fatalf("sizeof(cgPoint) = %d, want 16", unsafe.Sizeof(cgPoint{}))
	}

	if err := ensureDarwinAuthKit(); err != nil {
		t.Fatalf("first ensureDarwinAuthKit failed: %v", err)
	}
	if err := ensureDarwinAuthKit(); err != nil {
		t.Fatalf("second ensureDarwinAuthKit failed: %v", err)
	}
	if objc.GetClass("AudiliberateAuthWindowDelegate") == 0 {
		t.Fatal("AudiliberateAuthWindowDelegate ObjC class was not registered")
	}
}
