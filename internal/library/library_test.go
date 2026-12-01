package library

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/KeesTucker/slurparr/internal/tag"
)

func TestSearchNeedsEveryWordAndDeleteForgetsTheFile(t *testing.T) {
	root := t.TempDir()
	l := New(root)
	killshot := filepath.Join(root, "Sad Night Dynamite", "Sad Night Dynamite (2020)", "05 - Killshot.mp3")
	_ = os.MkdirAll(filepath.Dir(killshot), 0o755)
	_ = os.WriteFile(killshot, []byte("not really audio"), 0o644)
	l.songs = map[string]Song{
		killshot: {Path: killshot, RecordingID: "rec-killshot", Title: "Killshot", Artist: "Sad Night Dynamite"},
		filepath.Join(root, "Eminem", "Kamikaze", "Killshot.mp3"): {Path: filepath.Join(root, "Eminem", "Kamikaze", "Killshot.mp3"), Title: "Killshot", Artist: "Eminem"},
	}
	l.index = map[string]string{"rec-killshot": killshot}
	if found := l.Search("killshot"); len(found) != 2 {
		t.Errorf("killshot found %d songs", len(found))
	}
	if found := l.Search("killshot dynamite"); len(found) != 1 || found[0].Path != killshot {
		t.Errorf("killshot dynamite found %+v", found)
	}
	if err := l.Delete(filepath.Join(root, "..", "elsewhere.mp3")); err == nil {
		t.Error("deleted a file the library doesn't list")
	}
	if err := l.Delete(killshot); err != nil {
		t.Fatal(err)
	}
	if _, has := l.Has("rec-killshot"); has {
		t.Error("the deleted recording is still indexed")
	}
	if _, err := os.Stat(filepath.Join(root, "Sad Night Dynamite")); !os.IsNotExist(err) {
		t.Error("the emptied artist folder is still there")
	}
	if found := l.Search("dynamite"); len(found) != 0 {
		t.Errorf("the deleted song is still found: %+v", found)
	}
}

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
