package musicbrainz

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func recording(id, title, artist string, releases int) map[string]any {
	return map[string]any{
		"id": id, "title": title,
		"artist-credit": []any{map[string]any{"name": artist, "artist": map[string]any{"name": artist}}},
		"releases":      make([]any, releases),
	}
}

// TestSearchSongsPutsTheSongAboveMashups uses what MusicBrainz answered for
// "charli xcx 360" on 2026-11-30, mashups and copies first.
func TestSearchSongsPutsTheSongAboveMashups(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"recordings": []any{
			recording("dragula", "360 Dragula (Charli XCX x Rob Zombie)", "iWillBattle", 1),
			recording("live", "Charli xcx: Live at the BBC", "Charli xcx", 1),
			recording("copy", "360", "Charli xcx", 1),
			recording("edit", "360 (Tom VR edit)", "Charli XCX", 1),
			recording("song", "360", "Charli xcx", 42),
		}})
	}))
	defer srv.Close()
	songs, err := New(srv.URL, nil).SearchSongs(t.Context(), "charli xcx 360")
	if err != nil {
		t.Fatal(err)
	}
	if songs[0].ID != "song" {
		t.Errorf("first is %s, want the one on 42 releases", songs[0].ID)
	}
	for _, s := range songs {
		if s.ID == "copy" {
			t.Error("the copy on one release wasn't dropped")
		}
	}
}

func TestSearchAlbumsPutsTheArtistsAlbumFirst(t *testing.T) {
	group := func(id, title, artist, kind string, count int) map[string]any {
		return map[string]any{"id": id, "title": title, "primary-type": kind, "count": count,
			"artist-credit": []any{map[string]any{"name": artist, "artist": map[string]any{"name": artist}}}}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"release-groups": []any{
			group("other", "Fine Art", "Fine Art", "Album", 1),
			group("single", "Fine Art", "KNEECAP", "Single", 1),
			group("album", "Fine Art", "KNEECAP", "Album", 4),
		}})
	}))
	defer srv.Close()
	groups, err := New(srv.URL, nil).SearchAlbums(t.Context(), "kneecap fine art")
	if err != nil {
		t.Fatal(err)
	}
	if groups[0].ID != "album" || groups[2].ID != "other" {
		t.Errorf("order %s %s %s", groups[0].ID, groups[1].ID, groups[2].ID)
	}
}
