package listenbrainz

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Shapes as api.listenbrainz.org sent them on 2026-11-28.
func TestCreatedForAndTracks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/1/user/kees/playlists/createdfor":
			fmt.Fprint(w, `{"playlists":[{"playlist":{
				"identifier":"https://listenbrainz.org/playlist/55f2a01f-3974-46ca-8461-a8a84886eba4",
				"title":"Weekly Exploration for kees, week of 2026-11-23 Mon","date":"2026-11-22T22:13:00.700111+00:00",
				"extension":{"https://musicbrainz.org/doc/jspf#playlist":{"additional_metadata":{"algorithm_metadata":{"source_patch":"weekly-exploration"}}}}}}]}`)
		case "/1/playlist/55f2a01f-3974-46ca-8461-a8a84886eba4":
			fmt.Fprint(w, `{"playlist":{"track":[
				{"identifier":["https://musicbrainz.org/recording/dad4820e"],"title":"Lydia","creator":"Dauwd","album":"Connecting The Dots"},
				{"identifier":"https://musicbrainz.org/recording/0fffc332","title":"Theme","creator":"Rival Consoles"},
				{"identifier":["https://example.com/no-recording"],"title":"Gone"}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New(srv.URL, nil)

	pls, err := c.CreatedFor(context.Background(), "kees")
	if err != nil {
		t.Fatal(err)
	}
	if len(pls) != 1 || pls[0].ID != "55f2a01f-3974-46ca-8461-a8a84886eba4" || pls[0].Patch != PatchWeeklyExploration || pls[0].Created.IsZero() {
		t.Fatalf("%+v", pls)
	}
	tracks, err := c.Tracks(context.Background(), pls[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	// Both identifier shapes read; a track with no recording is dropped.
	if len(tracks) != 2 || tracks[0].RecordingID != "dad4820e" || tracks[0].Artist != "Dauwd" || tracks[1].RecordingID != "0fffc332" {
		t.Fatalf("%+v", tracks)
	}
}
