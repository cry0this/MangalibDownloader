package api

type MangaResponse struct {
	Data Manga `json:"data"`
	Meta any   `json:"meta,omitempty"`
}

type Manga struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	RusName string `json:"rus_name"`
	Slug    string `json:"slug"`
	SlugURL string `json:"slug_url"`
	Teams   []Team `json:"teams"`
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
