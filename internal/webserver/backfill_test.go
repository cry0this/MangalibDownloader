package webserver

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/cry0this/MangalibDownloader/internal/jobs"
)

func TestBackfillChapterFiles(t *testing.T) {
	dir := t.TempDir()

	// legacy chapter without File, CBZ exists in the manga dir
	mangaDir := filepath.Join(dir, "Manga X")
	if err := os.MkdirAll(mangaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeCBZ := func(p string) {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeCBZ(filepath.Join(mangaDir, "Ch 1.cbz"))
	// team subdir chapter
	if err := os.MkdirAll(filepath.Join(mangaDir, "Team A"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeCBZ(filepath.Join(mangaDir, "Team A", "Ch 2.cbz"))
	// no file on disk
	writeCBZ(filepath.Join(mangaDir, "Ch 3.cbz"))

	now := time.Now()
	job := &jobs.Job{
		ID: "j1", URL: "https://mangalib.me/ru/manga/1--x", MangaName: "Manga X",
		Status: jobs.StatusDone,
		Chapters: []jobs.JobChapter{
			{Name: "Ch 1", Status: "done"},
			{Name: "Ch 2", Status: "done"},
			{Name: "Ch 3", Status: "failed", Error: "boom"},
			{Name: "Ch 4", Status: "done"}, // nothing on disk
		},
		CreatedAt: now, Updated: now,
	}

	// backfill needs only DownloadsDir; groups come straight from GroupJobs
	s := &Server{opts: Options{DownloadsDir: dir}}
	groups := GroupJobs([]*jobs.Job{job})
	s.backfillChapterFiles(groups)

	ch := map[string]string{}
	for _, c := range groups[0].Chapters {
		ch[c.Name] = c.File
	}

	if ch["Ch 1"] != filepath.ToSlash(filepath.Join("Manga X", "Ch 1.cbz")) {
		t.Errorf("Ch 1 file = %q, want backfilled", ch["Ch 1"])
	}
	if ch["Ch 2"] != filepath.ToSlash(filepath.Join("Manga X", "Team A", "Ch 2.cbz")) {
		t.Errorf("Ch 2 file = %q, want team subdir", ch["Ch 2"])
	}
	if ch["Ch 3"] != "" {
		t.Errorf("Ch 3 (failed) file = %q, want empty", ch["Ch 3"])
	}
	if ch["Ch 4"] != "" {
		t.Errorf("Ch 4 file = %q, want empty (no file on disk)", ch["Ch 4"])
	}
}
