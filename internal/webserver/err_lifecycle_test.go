package webserver

import (
	"testing"
	"time"

	"github.com/cry0this/MangalibDownloader/internal/jobs"
)

func TestGroupJobsErrorLifecycle(t *testing.T) {
	now := time.Now()
	url := "https://mangalib.me/ru/manga/1--x"

	failed := &jobs.Job{
		ID: "j1", URL: url, MangaName: "X", Status: jobs.StatusFailed,
		Error:     `chapter "Ch 1": boom`,
		Chapters:  []jobs.JobChapter{{Name: "Ch 1", Status: "failed", Error: `chapter "Ch 1": boom`}},
		CreatedAt: now, Updated: now,
	}
	done := &jobs.Job{
		ID: "j2", URL: url, MangaName: "X", Status: jobs.StatusDone,
		Chapters:  []jobs.JobChapter{{Name: "Ch 1", Status: "done", Pages: 5, PageDone: 5}},
		CreatedAt: now.Add(time.Second), Updated: now.Add(time.Second),
	}

	// done is newer than failed -> error must be gone, regardless of order
	for _, list := range [][]*jobs.Job{{failed, done}, {done, failed}} {
		groups := GroupJobs(list)
		if len(groups[0].Errors) != 0 {
			t.Errorf("expected errors cleared after success, got %v", groups[0].Errors)
		}
		if groups[0].Chapters[0].Status != "done" {
			t.Errorf("chapter status = %q, want done", groups[0].Chapters[0].Status)
		}
	}

	// failed newer than done -> error must appear
	failedLater := &jobs.Job{
		ID: "j3", URL: url, MangaName: "X", Status: jobs.StatusFailed,
		Error:     `chapter "Ch 1": boom`,
		Chapters:  []jobs.JobChapter{{Name: "Ch 1", Status: "failed", Error: `chapter "Ch 1": boom`}},
		CreatedAt: now.Add(2 * time.Second), Updated: now.Add(2 * time.Second),
	}
	for _, list := range [][]*jobs.Job{{done, failedLater}, {failedLater, done}} {
		groups := GroupJobs(list)
		if len(groups[0].Errors) != 1 {
			t.Errorf("expected 1 error after failure, got %v", groups[0].Errors)
		}
		if groups[0].Chapters[0].Status != "failed" {
			t.Errorf("chapter status = %q, want failed", groups[0].Chapters[0].Status)
		}
	}
}

// a newer cleared record wins over an older done one
func TestGroupJobsClearedWinsOverDone(t *testing.T) {
	now := time.Now()
	url := "https://mangalib.me/ru/manga/1--x"

	done := &jobs.Job{
		ID: "j1", URL: url, MangaName: "X", Status: jobs.StatusDone,
		Chapters:  []jobs.JobChapter{{Name: "Ch 1", Status: "done", File: "X/Ch 1.cbz"}},
		CreatedAt: now, Updated: now,
	}
	cleared := &jobs.Job{
		ID: "j2", URL: url, MangaName: "X", Status: jobs.StatusDone,
		Chapters:  []jobs.JobChapter{{Name: "Ch 1", Status: "cleared"}},
		CreatedAt: now, Updated: now.Add(time.Second),
	}

	// newest-first order (as Store.List returns)
	groups := GroupJobs([]*jobs.Job{cleared, done})
	if got := groups[0].Chapters[0].Status; got != "cleared" {
		t.Errorf("status = %q, want cleared (newest record)", got)
	}
	// reversed order must give the same result
	groups = GroupJobs([]*jobs.Job{done, cleared})
	if got := groups[0].Chapters[0].Status; got != "cleared" {
		t.Errorf("status = %q, want cleared regardless of order", got)
	}
}
