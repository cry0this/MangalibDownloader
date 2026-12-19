package mangalib

import "testing"

func TestValidateURL(t *testing.T) {
	valid := []string{
		"https://mangalib.me/some-manga",
		"http://mangalib.me/some-manga",
		"https://www.mangalib.me/some-manga",
		"https://mangalib.me/some-manga?ref=1",
	}
	for _, u := range valid {
		if err := validateURL(u); err != nil {
			t.Errorf("validateURL(%q) = %v, want nil", u, err)
		}
	}

	invalid := []string{
		"https://example.com/manga",
		"https://mangalib.me",
		"https://mangalib.me/",
		"",
	}
	for _, u := range invalid {
		if err := validateURL(u); err == nil {
			t.Errorf("validateURL(%q) = nil, want error", u)
		}
	}
}

func TestGetSlug(t *testing.T) {
	tests := map[string]string{
		"https://mangalib.me/some-manga":         "some-manga",
		"https://mangalib.me/some-manga/":        "some-manga",
		"https://www.mangalib.me/some-manga?x=1": "some-manga",
		"http://mangalib.me/some-manga/1":        "1",
	}
	for url, want := range tests {
		got, err := getSlug(url)
		if err != nil {
			t.Errorf("getSlug(%q) error: %v", url, err)
			continue
		}
		if got != want {
			t.Errorf("getSlug(%q) = %q, want %q", url, got, want)
		}
	}

	if _, err := getSlug("https://example.com/manga"); err == nil {
		t.Error("getSlug with wrong host: want error, got nil")
	}
}
