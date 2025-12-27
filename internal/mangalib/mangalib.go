package mangalib

import (
	"context"
	"fmt"
	"slices"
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
	URL    string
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

func (m *Manga) GetNames() []string {
	return []string{m.getData().RusName, m.getData().Name}
}

func (m *Manga) GetBranches() map[int64][]string {
	m.logger.Debug("getting branches")

	branches := map[int64][]string{}

	for _, team := range m.getData().Teams {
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

	return branches
}

func (m *Manga) GetChapters(ctx context.Context) ([]api.Chapter, error) {
	if len(m.chaptersCache) == 0 {
		chapters, err := m.client.GetChapters(ctx, m.getData().SlugURL)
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

	filtered := make([]api.Chapter, len(chapters))
	copy(filtered, chapters)

	filtered = slices.DeleteFunc(filtered, func(ce api.Chapter) bool {
		return !slices.ContainsFunc(ce.Branches, func(b api.Branch) bool {
			return b.BranchID == branchID
		})
	})

	return filtered, nil
}

func (m *Manga) GetChapterPagesURLs(ctx context.Context, chapter api.Chapter, branchID int64) (map[int64]string, error) {
	pages, err := m.client.GetChapterPages(ctx, m.getData().SlugURL, chapter, branchID)
	if err != nil {
		return nil, err
	}

	result := map[int64]string{}

	for _, p := range pages.Pages {
		result[p.Slug] = fmt.Sprintf("%s/%s", m.getImageServerURL(), strings.TrimLeft(p.URL, "/"))
	}

	return result, nil
}

func (m *Manga) getData() *api.Manga {
	if m.manga == nil {
		panic("manga is not built")
	}
	return m.manga
}

func (m *Manga) getImageServerURL() string {
	if m.imageServer == nil {
		panic("manga is not built")
	}
	return m.imageServer.URL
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
