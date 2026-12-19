package webserver

import (
	"testing"
	"time"

	"github.com/cry0this/MangalibDownloader/internal/jobs"
)

func TestGroupJobsPreservesFile(t *testing.T) {
	now := time.Now()
	url := "https://mangalib.me/ru/manga/1--x"

	// old job without file
	old := &jobs.Job{
		ID: "j1", URL: url, MangaName: "X", Status: jobs.StatusDone,
		Chapters:  []jobs.JobChapter{{Name: "Ch 1", Status: "done", Pages: 5, PageDone: 5}},
		CreatedAt: now, Updated: now,
	}
	// new job with file
	new := &jobs.Job{
		ID: "j2", URL: url, MangaName: "X", Status: jobs.StatusDone,
		Chapters:  []jobs.JobChapter{{Name: "Ch 1", Status: "done", Pages: 5, PageDone: 5, File: "X/Ch 1.cbz"}},
		CreatedAt: now.Add(time.Second), Updated: now.Add(time.Second),
	}

	groups := GroupJobs([]*jobs.Job{old, new})
	if groups[0].Chapters[0].File != "X/Ch 1.cbz" {
		t.Errorf("file = %q, want X/Ch 1.cbz", groups[0].Chapters[0].File)
	}
}
