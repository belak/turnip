package review_test

import (
	"strings"
	"testing"

	"github.com/belak/turnip/internal/review"
	"github.com/belak/turnip/internal/testkit"
)

func TestRenderLibraryGolden(t *testing.T) {
	album := &review.Album{
		Header: "Kind of Blue | Miles Davis", From: "/mp3/Miles Davis/Kind of Blue", To: "/mp3/Miles Davis/Kind of Blue",
		Tracks: []review.Track{{From: "01. So What.mp3", To: "01. So What.mp3", Changes: []review.Change{
			{Tag: "TITLE", Old: []string{"So what"}, New: []string{"So What"}},
		}}},
		Steps: []review.Step{{Phase: "write", Action: "1 file"}},
	}
	l := &review.Library{
		Header: "mirror default", From: "/music", To: "/mp3", Lines: []string{"lame --noreplaygain -V 0, cover embedded at 500px"},
		Albums: []review.LibraryAlbum{
			{Name: "Miles Davis/Kind of Blue", Summary: "write 1", Screen: album},
			{Name: "Miles Davis/Bitches Brew", Summary: "encode 6", Screen: &review.Album{From: "/mp3/Miles Davis/Bitches Brew"}},
			{Name: "Surround/Album", Errors: []string{"01.flac: 6 channels; the MP3 encoder takes mono or stereo"}},
			{Name: "Gone/Album/ (no album in the library)", Summary: "remove 3"},
		},
		Warnings: []string{"Other/Album: notes.txt was not made by turnip; left alone"},
		Steps:    []review.Step{{Phase: "remove", Action: "3 files"}, {Phase: "write", Action: "1 file"}, {Phase: "encode", Action: "6 files"}},
		UpToDate: 1832,
	}
	var b strings.Builder
	for _, all := range []bool{false, true} {
		b.WriteString("=== all " + map[bool]string{false: "off", true: "on"}[all] + "\n")
		review.RenderLibrary(&b, l, review.Options{All: all})
		b.WriteString("\n")
	}
	testkit.Golden(t, "library.golden", b.String())
}
