package api

import (
	"encoding/json"
	"testing"
)

func TestChapterFileName(t *testing.T) {
	tests := []struct {
		chapter Chapter
		want    string
	}{
		{
			chapter: Chapter{Volume: "1", Number: "15"},
			want:    "Vol 1 - Ch 15",
		},
		{
			chapter: Chapter{Volume: "1", Number: "15", Name: "Intro: The Return"},
			want:    "Vol 1 - Ch 15 - Intro_ The Return",
		},
		{
			chapter: Chapter{Volume: "2", Number: "10.5", Name: "a/b\\c:d*e?f\"g<h>i|j"},
			want:    "Vol 2 - Ch 10.5 - a_b_c_d_e_f_g_h_i_j",
		},
	}

	for _, tt := range tests {
		if got := ChapterFileName(tt.chapter); got != tt.want {
			t.Errorf("ChapterFileName(%+v) = %q, want %q", tt.chapter, got, tt.want)
		}
	}
}

// TestMangaResponseNotFoundToast verifies that the API's "Not Found" toast
// is recognized as an error response instead of silent zero-value data.
func TestMangaResponseNotFoundToast(t *testing.T) {
	var resp MangaResponse
	body := `{"data":{"toast":{"type":"silent","message":"Not Found"}}}`
	if err := json.Unmarshal([]byte(body), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Data.Toast == nil {
		t.Fatal("toast not parsed")
	}
	if resp.Data.Toast.Message != "Not Found" {
		t.Errorf("toast message = %q", resp.Data.Toast.Message)
	}
}
