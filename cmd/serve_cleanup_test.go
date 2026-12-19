package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/cry0this/MangalibDownloader/internal/jobs"
)

func TestRemoveJobFiles(t *testing.T) {
	dir := t.TempDir()

	mangaDir := filepath.Join(dir, "Manga X")
	if err := os.MkdirAll(mangaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(rel string) string {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return rel
	}

	job := &jobs.Job{
		Chapters: []jobs.JobChapter{
			{Name: "Ch 1", File: write("Manga X/Ch 1.cbz")},
			{Name: "Ch 2", File: write("Manga X/Team A/Ch 2.cbz")},
			{Name: "Ch 3"}, // no file
			{Name: "Ch 4", File: "../../outside.cbz"}, // traversal, must be skipped
		},
	}

	if err := removeJobFiles(dir, job); err != nil {
		t.Fatal(err)
	}

	for _, rel := range []string{"Manga X/Ch 1.cbz", "Manga X/Team A/Ch 2.cbz"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); !os.IsNotExist(err) {
			t.Errorf("%s should be removed", rel)
		}
	}
}
