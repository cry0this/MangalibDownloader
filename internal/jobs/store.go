package jobs

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

// Status describes the lifecycle state of a download job.
type Status string

const (
	StatusPending  Status = "pending"
	StatusRunning  Status = "running"
	StatusDone     Status = "done"
	StatusFailed   Status = "failed"
	StatusCanceled Status = "canceled"
)

// JobChapter is one chapter inside a job.
type JobChapter struct {
	Name     string `json:"name"`
	Status   string `json:"status"` // pending, running, done, failed
	Error    string `json:"error,omitempty"`
	Pages    int    `json:"pages"`
	PageDone int    `json:"page_done"`
	// PagesKnown marks Pages as a real page count fetched from the API;
	// the zero value means the count is not known yet (Pages is 0 then).
	PagesKnown bool `json:"pages_known"`
	// Team is the translation team whose chapters were downloaded; empty
	// for jobs without an explicit branch (the default translation).
	// Downloads of the same chapter from different teams are separate
	// records and live in separate "<manga>/<team>" directories.
	Team string `json:"team,omitempty"`
	// File is the CBZ path relative to the downloads directory, set when
	// the chapter is downloaded successfully. Empty for skipped chapters.
	File string `json:"file,omitempty"`
	// Job is the ID of the job this record belongs to; set by the executor
	// so the UI can tell records of the active job from older ones.
	Job string `json:"job,omitempty"`
}

// Job is a single manga download task.
type Job struct {
	ID           string       `json:"id"`
	URL          string       `json:"url"`
	FromChapter  uint         `json:"from_chapter"`
	ChapterCount uint         `json:"chapter_count"` // 0 = all remaining chapters
	BranchID     int64        `json:"branch_id"`     // 0 = pick the translation with the most chapters
	Force        bool         `json:"force"`         // re-download even if the CBZ exists
	Status       Status       `json:"status"`
	Error        string       `json:"error,omitempty"`
	MangaName    string       `json:"manga_name,omitempty"`
	Chapters     []JobChapter `json:"chapters,omitempty"`
	CreatedAt    time.Time    `json:"created_at"`
	StartedAt    time.Time    `json:"started_at,omitempty"`
	Updated      time.Time    `json:"updated"`
}

// ErrNotFound is returned when a job ID does not exist.
var ErrNotFound = errors.New("job not found")

// Store persists jobs and executes them with a concurrency limit.
type Store struct {
	mu       sync.Mutex
	wg       sync.WaitGroup
	jobs     map[string]*Job
	order    []string
	persist  func(jobs []*Job) error
	runner   func(ctx context.Context, job *Job, emit func()) error
	maxConc  int
	notifyCh chan struct{}
}

// StoreOpts configures a Store.
type StoreOpts struct {
	Load    func() ([]*Job, error)
	Persist func(jobs []*Job) error
	Run     func(ctx context.Context, job *Job, emit func()) error
	MaxConc int
}

// NewStore creates a store, loading existing jobs.
func NewStore(opts StoreOpts) (*Store, error) {
	s := &Store{
		jobs:     map[string]*Job{},
		persist:  opts.Persist,
		runner:   opts.Run,
		maxConc:  opts.MaxConc,
		notifyCh: make(chan struct{}, 1),
	}
	if s.maxConc <= 0 {
		s.maxConc = 1
	}

	if opts.Load != nil {
		jobs, err := opts.Load()
		if err != nil {
			return nil, fmt.Errorf("loading jobs: %w", err)
		}
		marked := false
		for _, j := range jobs {
			if j.Status == StatusRunning || j.Status == StatusPending {
				j.Status = StatusFailed
				j.Error = "interrupted by server restart"
				marked = true
			}
			s.jobs[j.ID] = j
			s.order = append(s.order, j.ID)
		}
		// persist the corrected statuses so the file does not keep
		// claiming a job is running after a restart
		if marked {
			_ = s.save()
		}
	}

	return s, nil
}

// SetMaxConc updates the concurrency limit at runtime.
func (s *Store) SetMaxConc(n int) {
	s.mu.Lock()
	if n > 0 {
		s.maxConc = n
	}
	s.mu.Unlock()
}

func (s *Store) Get(id string) (*Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	j, ok := s.jobs[id]
	if !ok {
		return nil, ErrNotFound
	}
	return j, nil
}

// List returns jobs newest-first.
func (s *Store) List() []*Job {
	s.mu.Lock()
	defer s.mu.Unlock()

	out := make([]*Job, 0, len(s.order))
	for i := len(s.order) - 1; i >= 0; i-- {
		out = append(out, s.jobs[s.order[i]])
	}
	return out
}

// Add creates a pending job and schedules it.
func (s *Store) Add(url string, fromChapter, count uint, branchID int64, force bool) (*Job, error) {
	if url == "" {
		return nil, errors.New("url is required")
	}

	s.mu.Lock()
	j := &Job{
		ID:           newID(),
		URL:          url,
		FromChapter:  fromChapter,
		ChapterCount: count,
		BranchID:     branchID,
		Force:        force,
		Status:       StatusPending,
		CreatedAt:    time.Now().UTC(),
		Updated:      time.Now().UTC(),
	}
	s.jobs[j.ID] = j
	s.order = append(s.order, j.ID)
	s.mu.Unlock()

	if err := s.save(); err != nil {
		return nil, err
	}

	s.kick()
	return j, nil
}

// Cancel marks a pending or running job as canceled.
func (s *Store) Cancel(id string) error {
	s.mu.Lock()
	j, ok := s.jobs[id]
	if !ok {
		s.mu.Unlock()
		return ErrNotFound
	}
	if j.Status != StatusPending && j.Status != StatusRunning {
		s.mu.Unlock()
		return fmt.Errorf("job is already %s", j.Status)
	}
	j.Status = StatusCanceled
	j.Error = "canceled by user"
	j.Updated = time.Now().UTC()
	s.mu.Unlock()

	return s.save()
}

// Delete removes a finished job.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	j, ok := s.jobs[id]
	if !ok {
		s.mu.Unlock()
		return ErrNotFound
	}
	if j.Status == StatusRunning {
		s.mu.Unlock()
		return errors.New("cannot delete a running job")
	}

	delete(s.jobs, id)
	for i, oid := range s.order {
		if oid == id {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
	s.mu.Unlock()

	return s.save()
}

// JobsFinishedBefore returns finished (done/failed/canceled) jobs whose
// last update is older than the cutoff.
func (s *Store) JobsFinishedBefore(cutoff time.Time) []*Job {
	s.mu.Lock()
	defer s.mu.Unlock()

	var out []*Job
	for _, id := range s.order {
		j := s.jobs[id]
		if j.Status == StatusDone || j.Status == StatusFailed || j.Status == StatusCanceled {
			if j.Updated.Before(cutoff) {
				out = append(out, j)
			}
		}
	}
	return out
}

// ClearFilesBefore marks downloaded chapters of finished jobs older than the
// cutoff as cleared: the recorded file is dropped and the chapter status
// becomes "cleared", keeping the history so the chapters can be downloaded
// again. Returns the number of cleared chapters.
func (s *Store) ClearFilesBefore(cutoff time.Time) int {
	s.mu.Lock()
	n := 0
	for _, id := range s.order {
		j := s.jobs[id]
		if j.Status != StatusDone && j.Status != StatusFailed && j.Status != StatusCanceled {
			continue
		}
		if !j.Updated.Before(cutoff) {
			continue
		}
		for i := range j.Chapters {
			ch := &j.Chapters[i]
			if ch.Status != "done" {
				continue
			}
			ch.Status = "cleared"
			ch.File = ""
			n++
		}
	}
	s.mu.Unlock()

	if n > 0 {
		_ = s.save()
		s.kick() // notify SSE clients
	}
	return n
}

func (s *Store) save() error {
	s.mu.Lock()
	jobs := make([]*Job, 0, len(s.order))
	for _, id := range s.order {
		jobs = append(jobs, s.jobs[id])
	}
	s.mu.Unlock()

	// chapter records may be written by parallel chapter downloads of a
	// running job; the executor serializes those writes with progressMu,
	// so hold it while persisting to avoid marshaling a half-updated job
	if s.persist == nil {
		return nil
	}
	progressMu.Lock()
	defer progressMu.Unlock()
	return s.persist(jobs)
}

func (s *Store) kick() {
	select {
	case s.notifyCh <- struct{}{}:
	default:
	}
}

// Schedule runs the scheduler loop until ctx is done. Running jobs are
// canceled through ctx; Schedule returns only after all of them have
// finished, so callers can shut down promptly.
func (s *Store) Schedule(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()

	for {
		select {
		case <-ctx.Done():
			s.wg.Wait()
			return
		case <-s.notifyCh:
		case <-t.C:
		}
		s.runPending(ctx)
	}
}

func (s *Store) runPending(ctx context.Context) {
	for {
		id, ok := s.nextPending()
		if !ok {
			return
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.execute(ctx, id)
		}()
	}
}

func (s *Store) nextPending() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	running := 0
	for _, j := range s.jobs {
		if j.Status == StatusRunning {
			running++
		}
	}
	if running >= s.maxConc {
		return "", false
	}

	for _, id := range s.order {
		if s.jobs[id].Status == StatusPending {
			return id, true
		}
	}
	return "", false
}

func (s *Store) execute(parent context.Context, id string) {
	emit := func() { s.kick() }

	s.mu.Lock()
	j := s.jobs[id]
	if j == nil || j.Status != StatusPending {
		s.mu.Unlock()
		return
	}
	j.Status = StatusRunning
	j.StartedAt = time.Now().UTC()
	j.Updated = time.Now().UTC()
	s.mu.Unlock()
	_ = s.save()

	ctx, cancel := context.WithCancel(parent)
	defer cancel()

	err := s.runner(ctx, j, emit)

	s.mu.Lock()
	switch {
	case err != nil && j.Status != StatusCanceled:
		j.Status = StatusFailed
		j.Error = err.Error()
	case j.Status == StatusCanceled:
		// canceled during run, keep canceled status
	default:
		j.Status = StatusDone
		// a successful run clears any error from a previous attempt
		j.Error = ""
	}
	j.Updated = time.Now().UTC()
	s.mu.Unlock()
	_ = s.save()

	s.kick()
}

var idCounter struct {
	sync.Mutex
	n uint64
}

func newID() string {
	idCounter.Lock()
	defer idCounter.Unlock()
	idCounter.n++
	return fmt.Sprintf("%d-%d", time.Now().Unix(), idCounter.n)
}
