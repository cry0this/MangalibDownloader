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

// TestGroupJobsKeepsTeamsApart verifies that downloading the same chapter
// numbers from two different translation teams produces separate history
// records: the second team must not overwrite the first team's chapters.
func TestGroupJobsKeepsTeamsApart(t *testing.T) {
	mk := func(id, team, status string, updated time.Time) *jobs.Job {
		return &jobs.Job{
			ID: id, URL: "https://mangalib.me/ru/manga/x", MangaName: "X",
			Status: jobs.StatusDone, Updated: updated,
			Chapters: []jobs.JobChapter{
				{Name: "Vol 1 - Ch 5", Status: status, Team: team, Job: id, Pages: 10, PageDone: 10, File: "X/" + team + "/Vol 1 - Ch 5.cbz"},
			},
		}
	}

	now := time.Now()
	older := mk("j1", "Team A", "done", now.Add(-time.Hour))
	newer := mk("j2", "Team B", "done", now)

	groups := GroupJobs([]*jobs.Job{newer, older})
	if len(groups) != 1 {
		t.Fatalf("groups = %d, want 1", len(groups))
	}
	if len(groups[0].Chapters) != 2 {
		t.Fatalf("chapters = %d, want 2 (one per team)", len(groups[0].Chapters))
	}

	teams := map[string]bool{}
	for _, c := range groups[0].Chapters {
		teams[c.Team] = true
	}
	if !teams["Team A"] || !teams["Team B"] {
		t.Errorf("teams = %v, want both Team A and Team B", teams)
	}
}

// TestGroupJobsTeamsList verifies that the group carries the distinct
// translation teams of its history for the UI chip grouping.
func TestGroupJobsTeamsList(t *testing.T) {
	mk := func(id, team string, updated time.Time) *jobs.Job {
		return &jobs.Job{
			ID: id, URL: "https://mangalib.me/ru/manga/x", MangaName: "X",
			Status: jobs.StatusDone, Updated: updated,
			Chapters: []jobs.JobChapter{{Name: "Ch 5", Status: "done", Team: team, Job: id}},
		}
	}
	now := time.Now()
	groups := GroupJobs([]*jobs.Job{
		mk("j1", "Team A", now.Add(-time.Hour)),
		mk("j2", "Team B", now),
		mk("j3", "Team A", now.Add(time.Minute)),
	})
	if len(groups) != 1 {
		t.Fatalf("groups = %d, want 1", len(groups))
	}
	teams := groups[0].Teams
	if len(teams) != 2 || teams[0] != "Team A" || teams[1] != "Team B" {
		t.Errorf("teams = %v, want [Team A Team B]", teams)
	}
}

// TestGroupJobsDeterministicOrder verifies that repeated grouping of the
// same jobs produces identical chapter order: the UI re-renders on every
// SSE update, and a nondeterministic order would make the expanded list
// collapse on its own.
func TestGroupJobsDeterministicOrder(t *testing.T) {
	mk := func(id, team string, updated time.Time) *jobs.Job {
		return &jobs.Job{
			ID: id, URL: "https://mangalib.me/ru/manga/x", MangaName: "X",
			Status: jobs.StatusDone, Updated: updated,
			Chapters: []jobs.JobChapter{
				{Name: "Ch 5", Status: "done", Team: team, Job: id, File: "X/" + team + "/Ch 5.cbz"},
				{Name: "Ch 3", Status: "done", Team: team, Job: id, File: "X/" + team + "/Ch 3.cbz"},
			},
		}
	}
	now := time.Now()
	list := []*jobs.Job{
		mk("j1", "Team B", now.Add(-time.Hour)),
		mk("j2", "Team A", now.Add(-time.Minute)),
	}

	var first []string
	for i := 0; i < 20; i++ {
		groups := GroupJobs(list)
		if len(groups) != 1 || len(groups[0].Chapters) != 4 {
			t.Fatalf("unexpected groups: %+v", groups)
		}
		var order []string
		for _, c := range groups[0].Chapters {
			order = append(order, c.Name+"|"+c.Team)
		}
		if i == 0 {
			first = order
			continue
		}
		for k := range order {
			if order[k] != first[k] {
				t.Fatalf("chapter order differs between renders:\n%v\n%v", first, order)
			}
		}
	}
	// same chapter numbers from different teams must stay adjacent and
	// ordered by team name
	if first[0] != "Ch 3|Team A" || first[1] != "Ch 3|Team B" {
		t.Errorf("order = %v, want Ch 3 from Team A before Team B", first)
	}
}

// TestGroupJobsFailedStatus verifies that a failed job does not show as
// "done" in its manga group: the group status must reflect the failure so
// interrupted jobs are visible after a restart.
func TestGroupJobsFailedStatus(t *testing.T) {
	now := time.Now()
	job := &jobs.Job{
		ID: "j1", URL: "https://mangalib.me/ru/manga/x", MangaName: "X",
		Status: jobs.StatusFailed, Error: "interrupted by server restart",
		Chapters:  []jobs.JobChapter{{Name: "Ch 1", Status: "failed", Error: "interrupted by server restart", Job: "j1"}},
		CreatedAt: now, Updated: now,
	}

	groups := GroupJobs([]*jobs.Job{job})
	if len(groups) != 1 {
		t.Fatalf("groups = %d, want 1", len(groups))
	}
	if groups[0].Status != "failed" {
		t.Errorf("group status = %q, want failed", groups[0].Status)
	}
	if groups[0].JobError != "interrupted by server restart" {
		t.Errorf("job error = %q", groups[0].JobError)
	}
}
