package webserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sirupsen/logrus"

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

// TestTemplatesLocalize verifies that every page template includes the
// shared i18n partial and that the rendered pages contain the language
// switcher and localized strings in both languages.
func TestTemplatesLocalize(t *testing.T) {
	srv, err := NewServer(Options{Logger: logrus.New()}, nil)
	if err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"index.html", "login.html", "manga.html", "settings.html"} {
		var buf bytes.Buffer
		err := srv.tmpl.ExecuteTemplate(&buf, name, map[string]any{
			"AuthOn":         false,
			"CacheMaxAge":    "24h",
			"CacheMaxAgeSec": 86400,
		})
		if err != nil {
			t.Fatalf("rendering %s: %v", name, err)
		}
		out := buf.String()
		if !strings.Contains(out, "I18N") {
			t.Errorf("%s: i18n partial not included", name)
		}
		// the partial must be wrapped in script tags: html/template escapes
		// the content of .js.html files as text, so an unwrapped include
		// would render the JavaScript as visible page text
		blocks := strings.Count(out, "<script>")
		if blocks != 2 {
			t.Errorf("%s: expected 2 script blocks (i18n + page), got %d", name, blocks)
		}
		if i := strings.Index(out, "<script>"); i >= 0 {
			seg := out[i:]
			if j := strings.Index(seg, "I18N"); j >= 0 && !strings.Contains(seg[:j], ">") {
				t.Errorf("%s: i18n code appears outside script tags", name)
			}
		}
		if name == "index.html" {
			// the show-all toggle must keep the chapter count in its label
			// in both states, otherwise the count disappears after hiding
			// the expanded chapter list
			if !strings.Contains(out, "data-count=") {
				t.Errorf("%s: toggle missing data-count attribute", name)
			}
			// the full list must be collapsible from more than one chapter
			if !strings.Contains(out, "const collapsible = count > 1") {
				t.Errorf("%s: chapter list not collapsible above one chapter", name)
			}
			if !strings.Contains(out, "+' ('+a.dataset.count+')'") {
				t.Errorf("%s: toggle label does not keep the count when hiding", name)
			}
			// the expanded list container must be hidden by the toggle:
			// the CSS has to cover the container class used in the markup
			if !strings.Contains(out, ".chips-wrap.hidden{display:none}") &&
				!strings.Contains(out, ".chips.hidden,.chips-wrap.hidden{display:none}") {
				t.Errorf("%s: toggle container is not covered by hidden CSS", name)
			}
		}
		if !strings.Contains(out, "langSlot") {
			t.Errorf("%s: language switcher slot missing", name)
		}
	}
}

// TestIsSlugNotFound verifies the slug-not-found detection used to map
// preview failures to 404 instead of 502.
func TestIsSlugNotFound(t *testing.T) {
	if !isSlugNotFound(fmt.Errorf("failed to fetch data: %w", fmt.Errorf("status code: 404"))) {
		t.Error("status 404 must be detected")
	}
	if !isSlugNotFound(&json.SyntaxError{}) {
		t.Error("JSON syntax error must be detected")
	}
	if isSlugNotFound(errors.New("context deadline exceeded")) {
		t.Error("timeout must not be detected as not found")
	}
	if isSlugNotFound(fmt.Errorf("status code: 502")) {
		t.Error("502 must not be detected as not found")
	}
}
