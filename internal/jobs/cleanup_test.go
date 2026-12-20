package jobs

import (
	"context"
	"fmt"
	"sync"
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

func TestScheduleRunsJobsInParallelUpToMaxConc(t *testing.T) {
	release := make(chan struct{})

	var (
		mu      sync.Mutex
		running int
		peak    int
		started = make(chan struct{}, 8)
	)

	s := newTestStore()
	s.maxConc = 3
	s.runner = func(ctx context.Context, j *Job, emit func()) error {
		mu.Lock()
		running++
		if running > peak {
			peak = running
		}
		mu.Unlock()
		started <- struct{}{}
		<-release
		mu.Lock()
		running--
		mu.Unlock()
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Schedule(ctx)
	}()

	for i := 0; i < 6; i++ {
		if _, err := s.Add(fmt.Sprintf("https://mangalib.me/ru/manga/m-%d", i), 0, 0, 0, false); err != nil {
			t.Fatal(err)
		}
	}

	// wait until all jobs that can run concurrently have started
	for i := 0; i < 3; i++ {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d of %d expected concurrent jobs started", i, 3)
		}
	}

	mu.Lock()
	gotPeak := peak
	mu.Unlock()
	if gotPeak != 3 {
		t.Errorf("peak concurrency = %d, want 3 (MaxJobs)", gotPeak)
	}
	if running != 3 {
		t.Errorf("running = %d, want 3", running)
	}

	close(release)
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Schedule did not return after cancel")
	}
}

func TestSetMaxConcLimitsConcurrency(t *testing.T) {
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var first sync.Once

	var (
		mu      sync.Mutex
		running int
		peak    int
	)

	s := newTestStore()
	s.maxConc = 4
	s.runner = func(ctx context.Context, j *Job, emit func()) error {
		mu.Lock()
		running++
		if running > peak {
			peak = running
		}
		isFirst := running == 1
		mu.Unlock()

		if isFirst {
			first.Do(func() { close(firstStarted) })
			<-releaseFirst
		}

		mu.Lock()
		running--
		mu.Unlock()
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Schedule(ctx)
	}()

	for i := 0; i < 5; i++ {
		if _, err := s.Add(fmt.Sprintf("https://mangalib.me/ru/manga/m-%d", i), 0, 0, 0, false); err != nil {
			t.Fatal(err)
		}
	}

	// wait for the first job to start, then lower the limit at runtime
	select {
	case <-firstStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("no job started")
	}
	s.SetMaxConc(2)
	close(releaseFirst)

	// with the lowered limit at most 2 jobs may run concurrently even
	// though 5 were queued with maxConc = 4
	deadline := time.After(10 * time.Second)
	for {
		mu.Lock()
		p := peak
		mu.Unlock()
		if p <= 2 {
			break
		}
		select {
		case <-deadline:
			t.Fatalf("peak concurrency = %d, want <= 2 after SetMaxConc(2)", p)
		case <-time.After(10 * time.Millisecond):
		}
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Schedule did not return after cancel")
	}
}

// TestNewStoreMarksInterruptedJobsFailed verifies that jobs left running or
// pending in the store are marked failed on load, and the corrected status
// is persisted so the file does not keep claiming the job is running.
func TestNewStoreMarksInterruptedJobsFailed(t *testing.T) {
	persisted := 0
	opts := StoreOpts{
		Load: func() ([]*Job, error) {
			return []*Job{
				{ID: "r", Status: StatusRunning},
				{ID: "p", Status: StatusPending},
				{ID: "d", Status: StatusDone},
			}, nil
		},
		Persist: func([]*Job) error {
			persisted++
			return nil
		},
		Run: func(ctx context.Context, j *Job, emit func()) error { return nil },
	}

	s, err := NewStore(opts)
	if err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"r", "p"} {
		j, err := s.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if j.Status != StatusFailed {
			t.Errorf("job %s status = %q, want failed", id, j.Status)
		}
		if j.Error != "interrupted by server restart" {
			t.Errorf("job %s error = %q", id, j.Error)
		}
	}
	if d, _ := s.Get("d"); d.Status != StatusDone {
		t.Errorf("done job status = %q, want done", d.Status)
	}
	if persisted == 0 {
		t.Error("corrected statuses were not persisted")
	}
}
