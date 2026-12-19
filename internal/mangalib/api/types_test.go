package api

import "testing"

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
