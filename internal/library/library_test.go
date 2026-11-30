package library

import (
	"testing"

	"github.com/KeesTucker/slurparr/internal/tag"
)

func TestRelativePathMatchesLidarrsLayout(t *testing.T) {
	cases := []struct {
		artist string
		tags   tag.Tags
		want   string
	}{
		{"Yeat", tag.Tags{Title: "ILUV", Album: "2093", Date: "2024-02-16", TrackNumber: 3, DiscTotal: 1}, "Yeat/2093 (2024)/03 - ILUV.flac"},
		{"Gorillaz", tag.Tags{Title: "New Gold", Album: "Cracker Island", Date: "2023", TrackNumber: 2, DiscNumber: 2, DiscTotal: 2}, "Gorillaz/Cracker Island (2023)/02-02 - New Gold.flac"},
		{"AC/DC", tag.Tags{Title: "What? Why: Now", Album: "Album."}, "AC+DC/Album/What Why - Now.flac"},
	}
	for _, c := range cases {
		if got := RelativePath(c.artist, c.tags, "flac"); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}
