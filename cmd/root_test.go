package cmd

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func TestPackToCBZ(t *testing.T) {
	src := t.TempDir()

	if err := os.WriteFile(filepath.Join(src, "001.png"), []byte("page-one"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "sub", "002.jpg"), []byte("page-two"), 0600); err != nil {
		t.Fatal(err)
	}

	dst := filepath.Join(t.TempDir(), "chapter.cbz")
	if err := packToCBZ(src, dst); err != nil {
		t.Fatal(err)
	}

	r, err := zip.OpenReader(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	got := map[string]string{}
	for _, f := range r.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, f.UncompressedSize64)
		if _, err := rc.Read(buf); err != nil {
			t.Fatal(err)
		}
		rc.Close()
		got[f.Name] = string(buf)
	}

	want := map[string]string{
		"001.png":     "page-one",
		"sub/002.jpg": "page-two",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d files in cbz, want %d: %v", len(got), len(want), got)
	}
	for name, content := range want {
		if got[name] != content {
			t.Errorf("cbz file %q = %q, want %q", name, got[name], content)
		}
	}
}

func TestPackToCBZMissingDir(t *testing.T) {
	err := packToCBZ(filepath.Join(t.TempDir(), "nonexistent"), filepath.Join(t.TempDir(), "x.cbz"))
	if err == nil {
		t.Fatal("packToCBZ on missing dir: want error, got nil")
	}
}
