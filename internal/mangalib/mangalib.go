package mangalib

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/sirupsen/logrus"

	"github.com/cry0this/MangalibDownloader/internal/mangalib/api"
)

const (
	mangalibHost          = "mangalib.me"
	namespace             = "mangalib"
	downloadImageServerId = "download"
)

type Manga struct {
	client        *api.Client
	manga         *api.Manga
	chaptersCache []api.Chapter
	imageServer   *api.ImageServer
	logger        logrus.FieldLogger
}

type MangaOpts struct {
	Client *api.Client
	Logger logrus.FieldLogger
}

func NewManga(opts MangaOpts) *Manga {
	return &Manga{
		client: opts.Client,
		logger: opts.Logger.WithField("namespace", fmt.Sprintf("%s.Manga", namespace)),
	}
}

func (m *Manga) Build(ctx context.Context, url string) error {
	m.logger.Debug("initializing manga data")

	slug, err := getSlug(url)
	if err != nil {
		return err
	}

	manga, err := m.client.GetManga(ctx, slug)
	if err != nil {
		return err
	}

	m.manga = &manga

	imageServers, err := m.client.GetImageServers(ctx)
	if err != nil {
		return err
	}

	for _, s := range imageServers {
		if s.ID == downloadImageServerId {
			m.imageServer = &s
			break
		}
	}

	if m.imageServer == nil {
		return fmt.Errorf("image server for download not found")
	}

	return nil
}

func (m *Manga) GetNames() ([]string, error) {
	manga, err := m.getData()
	if err != nil {
		return nil, err
	}

	return []string{manga.RusName, manga.Name}, nil
}

func (m *Manga) GetBranches() (map[int64][]string, error) {
	m.logger.Debug("getting branches")

	manga, err := m.getData()
	if err != nil {
		return nil, err
	}

	branches := map[int64][]string{}

	for _, team := range manga.Teams {
		b, ok := branches[team.Details.BranchID]
		if !ok {
			branches[team.Details.BranchID] = []string{team.Name}
			continue
		}

		if slices.Contains(b, team.Name) {
			continue
		}

		branches[team.Details.BranchID] = append(b, team.Name)
	}

	return branches, nil
}

func (m *Manga) GetChapters(ctx context.Context) ([]api.Chapter, error) {
	if len(m.chaptersCache) == 0 {
		manga, err := m.getData()
		if err != nil {
			return nil, err
		}

		chapters, err := m.client.GetChapters(ctx, manga.SlugURL)
		if err != nil {
			return nil, err
		}
		m.chaptersCache = chapters
	}

	return m.chaptersCache, nil
}

func (m *Manga) GetChaptersByBranchID(ctx context.Context, branchID int64) ([]api.Chapter, error) {
	chapters, err := m.GetChapters(ctx)
	if err != nil {
		return nil, err
	}

	filtered := make([]api.Chapter, 0, len(chapters))
	for _, c := range chapters {
		if slices.ContainsFunc(c.Branches, func(b api.Branch) bool {
			return b.BranchID == branchID
		}) {
			filtered = append(filtered, c)
		}
	}

	return filtered, nil
}

func (m *Manga) GetChapterPagesURLs(ctx context.Context, chapter api.Chapter, branchID int64) (map[int64]string, error) {
	manga, err := m.getData()
	if err != nil {
		return nil, err
	}

	imageServerURL, err := m.getImageServerURL()
	if err != nil {
		return nil, err
	}

	pages, err := m.client.GetChapterPages(ctx, manga.SlugURL, chapter, branchID)
	if err != nil {
		return nil, err
	}

	result := make(map[int64]string, len(pages.Pages))
	for _, p := range pages.Pages {
		result[p.Slug] = fmt.Sprintf("%s/%s", imageServerURL, strings.TrimLeft(p.URL, "/"))
	}

	return result, nil
}

func (m *Manga) getData() (*api.Manga, error) {
	if m.manga == nil {
		return nil, fmt.Errorf("manga is not built")
	}
	return m.manga, nil
}

func (m *Manga) getImageServerURL() (string, error) {
	if m.imageServer == nil {
		return "", fmt.Errorf("manga is not built")
	}
	return m.imageServer.URL, nil
}

// PreviewInfo is lightweight manga data for the web UI manga page.
type PreviewInfo struct {
	Name     string           `json:"name"`
	RusName  string           `json:"rus_name"`
	Status   string           `json:"status"`
	CoverURL string           `json:"cover_url"`
	Branches []PreviewBranch  `json:"branches"`
	Chapters []PreviewChapter `json:"chapters"`
}

// PreviewBranch is a translation team available for the manga.
type PreviewBranch struct {
	BranchID int64  `json:"branch_id"`
	TeamName string `json:"team_name"`
	// ChapterCount is how many chapters this translation covers.
	ChapterCount int `json:"chapter_count"`
}

// PreviewChapter is one chapter in a preview listing.
type PreviewChapter struct {
	Index  int    `json:"index"`
	Number string `json:"number"`
	Volume string `json:"volume"`
	Name   string `json:"name"`
	// Downloaded marks chapters with a CBZ file on disk; Cleared marks
	// chapters previously downloaded but removed by cache cleanup.
	Downloaded bool `json:"downloaded"`
	Cleared    bool `json:"cleared"`
	// BranchIDs are the translation branches this chapter belongs to.
	BranchIDs []int64 `json:"branch_ids"`
}

// Preview fetches manga info and its chapter list without building the
// full downloader state. Used by the web UI manga page.
func Preview(ctx context.Context, client *api.Client, url string) (*PreviewInfo, error) {
	slug, err := getSlug(url)
	if err != nil {
		return nil, err
	}

	manga, err := client.GetManga(ctx, slug)
	if err != nil {
		return nil, err
	}

	chapters, err := client.GetChapters(ctx, manga.SlugURL)
	if err != nil {
		return nil, err
	}

	preview := &PreviewInfo{
		Name:    manga.Name,
		RusName: manga.RusName,
		Status:  manga.Status.Label,
		// prefer the full-size cover; the thumbnail is only a fallback
		CoverURL: manga.Cover.Default,
	}
	if preview.CoverURL == "" {
		preview.CoverURL = manga.Cover.Medium
	}
	if preview.CoverURL == "" {
		preview.CoverURL = manga.Cover.Thumbnail
	}

	// translation teams and how many chapters each one covers
	type branchCount struct {
		names []string
		count int
	}
	counts := map[int64]*branchCount{}
	for _, team := range manga.Teams {
		bc, ok := counts[team.Details.BranchID]
		if !ok {
			bc = &branchCount{}
			counts[team.Details.BranchID] = bc
		}
		bc.names = append(bc.names, team.Name)
	}
	for _, c := range chapters {
		for _, b := range c.Branches {
			if bc, ok := counts[b.BranchID]; ok {
				bc.count++
			}
		}
	}
	for id, bc := range counts {
		preview.Branches = append(preview.Branches, PreviewBranch{
			BranchID:     id,
			TeamName:     strings.Join(bc.names, " / "),
			ChapterCount: bc.count,
		})
	}
	sort.Slice(preview.Branches, func(i, j int) bool {
		return preview.Branches[i].BranchID < preview.Branches[j].BranchID
	})

	for _, c := range chapters {
		branchIDs := make([]int64, 0, len(c.Branches))
		for _, b := range c.Branches {
			branchIDs = append(branchIDs, b.BranchID)
		}
		preview.Chapters = append(preview.Chapters, PreviewChapter{
			Index:     int(c.Index),
			Number:    c.Number,
			Volume:    c.Volume,
			Name:      c.Name,
			BranchIDs: branchIDs,
		})
	}

	return preview, nil
}

func getSlug(url string) (string, error) {
	if err := validateURL(url); err != nil {
		return "", fmt.Errorf("failed to validate url: %v", err)
	}

	parts := strings.Split(url, "/")
	index := len(parts) - 1
	if parts[index] == "" {
		index--
	}

	slug := parts[index]
	if strings.Contains(slug, "?") {
		slug = strings.Split(slug, "?")[0]
	}

	if slug == "" {
		return "", fmt.Errorf("failed to parse url: slug is empty")
	}

	return slug, nil
}

func validateURL(url string) error {
	u := url

	for _, p := range []string{"https://", "http://", "www."} {
		if strings.HasPrefix(u, p) {
			u = strings.Replace(u, p, "", 1)
		}
	}

	parts := strings.Split(u, "/")

	if parts[0] != "mangalib.me" {
		return fmt.Errorf("source url must be %s", mangalibHost)
	}

	if len(parts) == 1 {
		return fmt.Errorf("url have no path")
	}

	if len(parts) <= 2 {
		if parts[1] == "" {
			return fmt.Errorf("url have empty path")
		}
	}

	return nil
}
