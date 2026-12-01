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

// TestFindRecordingReadsSpotifysTitles uses what MusicBrainz answered for Gorillaz on 2026-12-02: Spotify's titles
// carry features and " - Live from …", MusicBrainz's don't.
func TestFindRecordingReadsSpotifysTitles(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Query().Get("query"))
		_ = json.NewEncoder(w).Encode(map[string]any{"recordings": []any{
			recording("aries", "Aries", "Gorillaz", 17),
			recording("deja-vu-live", "Déjà vu (live from NW10)", "Gorillaz", 1),
			recording("feel-good", "Feel Good Inc.", "Gorillaz", 90),
			recording("feel-good-live", "Feel Good Inc. (live)", "Gorillaz", 3),
		}})
	}))
	defer srv.Close()
	c := New(srv.URL, nil)
	for _, want := range []struct{ title, id string }{
		{"Aries (feat. Peter Hook and Georgia)", "aries"},
		{"Déjà Vu (feat. Alicai Harley) - Live from NW10", "deja-vu-live"},
		{"Feel Good Inc. - 2005 Remaster", "feel-good"},
		{"Feel Good Inc.", "feel-good"},
	} {
		found, err := c.FindRecording(t.Context(), "Gorillaz,Georgia", want.title)
		if err != nil || found.ID != want.id {
			t.Errorf("%s: found %q, %v; want %s", want.title, found.ID, err, want.id)
		}
	}
	if _, err := c.FindRecording(t.Context(), "Gorillaz", "Feel Good Inc. - Live at the Apollo"); err == nil {
		t.Error("a live take matched a recording with another name")
	}
	if queries[1] != `recording:"Déjà Vu" AND artist:"Gorillaz"` {
		t.Errorf("searched %s", queries[1])
	}
}

// TestPickReleasePutsCompilationsLast is Killshot, on MusicBrainz on 2026-12-02: a Various Artists compilation came
// out before Sad Night Dynamite's own mixtape, and slurparr picked it.
func TestPickReleasePutsCompilationsLast(t *testing.T) {
	compilation := Release{ID: "100-greatest", Status: "Official", Date: "2020-12-18"}
	compilation.ReleaseGroup.PrimaryType, compilation.ReleaseGroup.SecondaryTypes = "Album", []string{"Compilation"}
	mixtape := Release{ID: "mixtape", Status: "Official", Date: "2021-02-26"}
	mixtape.ReleaseGroup.PrimaryType, mixtape.ReleaseGroup.SecondaryTypes = "Album", []string{"Mixtape/Street"}
	bootleg := Release{ID: "bootleg", Status: "Bootleg", Date: "2022"}
	bootleg.ReleaseGroup.PrimaryType = "Single"
	if got := pickRelease([]Release{compilation, mixtape}); got.ID != "mixtape" {
		t.Errorf("picked %s over the band's own mixtape", got.ID)
	}
	if got := pickRelease([]Release{compilation, bootleg}); got.ID != "bootleg" {
		t.Errorf("picked %s over even a bootleg", got.ID)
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
