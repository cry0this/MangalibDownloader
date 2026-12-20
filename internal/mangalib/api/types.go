package api

import (
	"errors"
	"fmt"
	"strings"
)

type MangaResponse struct {
	Data MangaData `json:"data"`
	Meta any       `json:"meta,omitempty"`
}

// MangaData is the data object of a manga response: either the manga
// itself or, when the request failed (for example the manga does not
// exist), a toast notification instead of manga fields.
type MangaData struct {
	Manga
	// Toast is set by the API when a request fails.
	Toast *Toast `json:"toast,omitempty"`
}

// Toast is the API's error notification object.
type Toast struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// ErrMangaNotFound is returned when the API responds with a "Not Found"
// toast instead of manga data.
var ErrMangaNotFound = errors.New("manga not found")

type Manga struct {
	ID      int64       `json:"id"`
	Name    string      `json:"name"`
	RusName string      `json:"rus_name"`
	Slug    string      `json:"slug"`
	SlugURL string      `json:"slug_url"`
	Status  MangaStatus `json:"status"`
	Cover   Cover       `json:"cover"`
	Teams   []Team      `json:"teams"`
}

// MangaStatus is the serialized release status object.
type MangaStatus struct {
	ID    int    `json:"id"`
	Label string `json:"label"`
}

// Cover holds mangalib image server URLs for the manga cover.
type Cover struct {
	Thumbnail string `json:"thumbnail"`
	Default   string `json:"default"`
	// Medium is an alternative full-size URL some responses use.
	Medium string `json:"md"`
}

type Team struct {
	ID      int64       `json:"id"`
	Name    string      `json:"name"`
	Details TeamDetails `json:"details"`
}

type TeamDetails struct {
	BranchID int64 `json:"branch_id"`
}

type ChaptersResponse struct {
	Data []Chapter `json:"data"`
}

type Chapter struct {
	ID       int64    `json:"id"`
	Index    int64    `json:"index"`
	Volume   string   `json:"volume"`
	Number   string   `json:"number"`
	Name     string   `json:"name"`
	Branches []Branch `json:"branches"`
}

type Branch struct {
	ID       int   `json:"id"`
	BranchID int64 `json:"branch_id"`
}

// ChapterFileName builds the CBZ file name for a chapter:
// "Vol <volume> - Ch <number>[- <name>]", sanitized for the filesystem.
func ChapterFileName(c Chapter) string {
	name := fmt.Sprintf("Vol %s - Ch %s", c.Volume, c.Number)
	if c.Name != "" {
		name += " - " + c.Name
	}
	return sanitizeFileName(name)
}

// sanitizeFileName removes characters that are illegal or problematic in
// file names across platforms.
func sanitizeFileName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

type ImageServersResponse struct {
	Data ImageServers `json:"data"`
}

type ImageServers struct {
	Data []ImageServer `json:"imageServers"`
}

type ImageServer struct {
	ID      string  `json:"id"`
	Label   string  `json:"label"`
	URL     string  `json:"url"`
	SiteIDS []int64 `json:"site_ids"`
}

type ChapterPagesResponse struct {
	Data ChapterPages `json:"data"`
}

type ChapterPages struct {
	ID       int64  `json:"id"`
	Volume   string `json:"volume"`
	Number   string `json:"number"`
	Name     string `json:"name"`
	BranchID int64  `json:"branch_id"`
	Pages    []Page `json:"pages"`
}

type Page struct {
	ID   int64  `json:"id"`
	Slug int64  `json:"slug"`
	URL  string `json:"url"`
}
