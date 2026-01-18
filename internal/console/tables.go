package console

import (
	"fmt"
	"strings"

	"github.com/jedib0t/go-pretty/v6/table"
	"github.com/jedib0t/go-pretty/v6/text"

	"github.com/cry0this/MangalibDownloader/internal/mangalib/api"
)

func RenderMangaTable(url, name string) {
	t := table.NewWriter()

	t.AppendRows([]table.Row{
		{"URL", url},
		{"Name", name},
	})

	fmt.Printf("\nGot manga info:\n%s\n", t.Render())
}

func RenderTranslationsTable(ids []int64, branches map[int64][]string, chapters map[int64]int64) {
	t := table.NewWriter()
	t.Style().Format.Header = text.FormatTitle

	t.AppendHeader(table.Row{"ID", "Translation", "Chapters"})

	for _, i := range ids {
		t.AppendRow(table.Row{i, strings.Join(branches[i], " / "), chapters[i]})
	}

	fmt.Printf("\nGot translations:\n%s\n", t.Render())
}

func RenderChaptersTable(chapters []api.Chapter) {
	t := table.NewWriter()
	t.Style().Format.Header = text.FormatTitle

	t.AppendHeader(table.Row{"#", "Volume", "Chapter", "Name"})

	for i, c := range chapters {
		t.AppendRow(table.Row{i, c.Volume, c.Number, c.Name})
	}

	fmt.Printf("\nGot chapters:\n%s\n", t.Render())
}
