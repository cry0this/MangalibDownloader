package jobs

import (
	"testing"
	"time"
)

func newTestStore() *Store {
	return &Store{
		jobs:     map[string]*Job{},
		persist:  func([]*Job) error { return nil },
		notifyCh: make(chan struct{}, 1),
	}
}

func TestJobsFinishedBefore(t *testing.T) {
	now := time.Now()
	s := newTestStore()

	add := func(id string, status Status, updated time.Time) {
		s.jobs[id] = &Job{ID: id, Status: status, Updated: updated}
		s.order = append(s.order, id)
	}

	add("old-done", StatusDone, now.Add(-48*time.Hour))
	add("new-done", StatusDone, now.Add(-1*time.Hour))
	add("old-running", StatusRunning, now.Add(-48*time.Hour))

	got := s.JobsFinishedBefore(now.Add(-24 * time.Hour))
	if len(got) != 1 || got[0].ID != "old-done" {
		t.Errorf("got %v, want only old-done", got)
	}
}

func TestClearFilesBefore(t *testing.T) {
	now := time.Now()
	s := newTestStore()

	oldDone := &Job{
		ID: "old", Status: StatusDone, Updated: now.Add(-48 * time.Hour),
		Chapters: []JobChapter{
			{Name: "Ch 1", Status: "done", File: "X/Ch 1.cbz"},
			{Name: "Ch 2", Status: "failed", Error: "boom"},
		},
	}
	newDone := &Job{
		ID: "new", Status: StatusDone, Updated: now.Add(-1 * time.Hour),
		Chapters: []JobChapter{{Name: "Ch 1", Status: "done", File: "X/Ch 1.cbz"}},
	}
	oldRunning := &Job{
		ID: "run", Status: StatusRunning, Updated: now.Add(-48 * time.Hour),
		Chapters: []JobChapter{{Name: "Ch 1", Status: "running"}},
	}
	for _, j := range []*Job{oldDone, newDone, oldRunning} {
		s.jobs[j.ID] = j
		s.order = append(s.order, j.ID)
	}

	n := s.ClearFilesBefore(now.Add(-24 * time.Hour))
	if n != 1 {
		t.Errorf("cleared = %d, want 1", n)
	}

	ch := oldDone.Chapters[0]
	if ch.Status != "cleared" || ch.File != "" {
		t.Errorf("old chapter = %+v, want cleared without file", ch)
	}
	if oldDone.Chapters[1].Status != "failed" {
		t.Error("failed chapter must be untouched")
	}
	if newDone.Chapters[0].Status != "done" || newDone.Chapters[0].File == "" {
		t.Error("recent job must be untouched")
	}
	if oldRunning.Chapters[0].Status != "running" {
		t.Error("running job must be untouched")
	}
}
