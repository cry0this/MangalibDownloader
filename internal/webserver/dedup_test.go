package webserver

import (
	"testing"
	"time"

	"github.com/cry0this/MangalibDownloader/internal/jobs"
)

// The same chapter may be stored under different names in different jobs
// ("Ch 15" vs "Vol 1 - Ch 15"); it must appear once in the group.
func TestGroupJobsDedupsChapterNameVariants(t *testing.T) {
	now := time.Now()
	url := "https://mangalib.me/ru/manga/1--x"

	short := &jobs.Job{
		ID: "j1", URL: url, MangaName: "X", Status: jobs.StatusDone,
		Chapters:  []jobs.JobChapter{{Name: "Ch 15", Status: "done", Pages: 20, PageDone: 20}},
		CreatedAt: now, Updated: now,
	}
	full := &jobs.Job{
		ID: "j2", URL: url, MangaName: "X", Status: jobs.StatusDone,
		Chapters:  []jobs.JobChapter{{Name: "Vol 1 - Ch 15", Status: "done", Pages: 20, PageDone: 20, File: "X/Vol 1 - Ch 15.cbz"}},
		CreatedAt: now.Add(time.Second), Updated: now.Add(time.Second),
	}

	groups := GroupJobs([]*jobs.Job{short, full})
	if len(groups) != 1 {
		t.Fatalf("groups = %d, want 1", len(groups))
	}
	if len(groups[0].Chapters) != 1 {
		t.Fatalf("chapters = %d, want 1 (deduped)", len(groups[0].Chapters))
	}
	// the newer job (full name) wins
	if got := groups[0].Chapters[0].Name; got != "Vol 1 - Ch 15" {
		t.Errorf("name = %q, want Vol 1 - Ch 15", got)
	}
	if groups[0].Chapters[0].File == "" {
		t.Error("file should be kept from the newest record")
	}
}

// chapters must be ordered by chapter number, not alphabetically
func TestGroupJobsSortsByChapterNumber(t *testing.T) {
	now := time.Now()
	url := "https://mangalib.me/ru/manga/1--x"

	names := []string{"Vol 1 - Ch 15", "Vol 1 - Ch 2", "Vol 1 - Ch 11", "Vol 1 - Ch 1", "Vol 1 - Ch 5"}
	chs := make([]jobs.JobChapter, len(names))
	for i, n := range names {
		chs[i] = jobs.JobChapter{Name: n, Status: "done"}
	}
	job := &jobs.Job{
		ID: "j1", URL: url, MangaName: "X", Status: jobs.StatusDone,
		Chapters: chs, CreatedAt: now, Updated: now,
	}

	groups := GroupJobs([]*jobs.Job{job})
	var got []string
	for _, c := range groups[0].Chapters {
		got = append(got, c.Name)
	}
	want := []string{"Vol 1 - Ch 1", "Vol 1 - Ch 2", "Vol 1 - Ch 5", "Vol 1 - Ch 11", "Vol 1 - Ch 15"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}
