package webserver

import (
	"testing"
	"time"

	"github.com/cry0this/MangalibDownloader/internal/jobs"
)

func TestGroupJobs(t *testing.T) {
	now := time.Now()

	mk := func(url, name string, status jobs.Status, chapters ...jobs.JobChapter) *jobs.Job {
		return &jobs.Job{
			ID:        name + "-" + string(status),
			URL:       url,
			MangaName: name,
			Status:    status,
			Chapters:  chapters,
			CreatedAt: now,
			Updated:   now,
		}
	}

	urlA := "https://mangalib.me/ru/manga/123--test-a"
	urlB := "https://www.mangalib.me/ru/manga/123--test-a/" // same manga, different form
	urlC := "https://mangalib.me/ru/manga/456--test-c"

	list := []*jobs.Job{
		mk(urlA, "Test A", jobs.StatusDone, jobs.JobChapter{Name: "Vol 1 - Ch 1", Status: "done", Pages: 5, PageDone: 5}),
		mk(urlB, "Test A", jobs.StatusDone, jobs.JobChapter{Name: "Vol 1 - Ch 2", Status: "done", Pages: 5, PageDone: 5}),
		mk(urlC, "Test C", jobs.StatusDone, jobs.JobChapter{Name: "Vol 1 - Ch 1", Status: "done"}),
	}

	groups := GroupJobs(list)

	if len(groups) != 2 {
		t.Fatalf("got %d groups, want 2", len(groups))
	}

	var a *MangaGroup
	for i := range groups {
		if groups[i].MangaName == "Test A" {
			a = &groups[i]
		}
	}
	if a == nil {
		t.Fatal("Test A group not found")
	}
	if len(a.Chapters) != 2 {
		t.Fatalf("Test A chapters = %d, want 2 (merged history)", len(a.Chapters))
	}
	if a.Chapters[0].Name != "Vol 1 - Ch 1" || a.Chapters[1].Name != "Vol 1 - Ch 2" {
		t.Errorf("chapters not sorted: %+v", a.Chapters)
	}
}

func TestGroupJobsActiveJob(t *testing.T) {
	now := time.Now()
	running := &jobs.Job{
		ID: "j1", URL: "https://mangalib.me/ru/manga/1--x", MangaName: "X",
		Status: jobs.StatusRunning, Chapters: []jobs.JobChapter{{Name: "Ch 1", Status: "running"}},
		CreatedAt: now, Updated: now,
	}

	groups := GroupJobs([]*jobs.Job{running})
	if len(groups) != 1 {
		t.Fatalf("got %d groups, want 1", len(groups))
	}
	if groups[0].Status != "running" || groups[0].ActiveJobID != "j1" {
		t.Errorf("group = %+v, want running with active job", groups[0])
	}
}

func TestNormalizeURL(t *testing.T) {
	tests := map[string]string{
		"https://mangalib.me/ru/manga/123--slug":     "123--slug",
		"http://www.mangalib.me/en/manga/123--slug/": "123--slug",
		"MANGALIB.ME/ru/manga/123--slug":             "123--slug",
		"https://mangalib.me/ru/manga/123--slug?x=1": "123--slug",
	}
	for in, want := range tests {
		if got := normalizeURL(in); got != want {
			t.Errorf("normalizeURL(%q) = %q, want %q", in, got, want)
		}
	}
}
