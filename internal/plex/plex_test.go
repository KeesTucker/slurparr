package plex

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRateUnlessRatedLeavesARatingGivenByHand(t *testing.T) {
	var rated []string
	plex := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/library/sections/1/all":
			rating := map[string]string{"rated": `, "userRating": 6`, "cleared": `, "userRating": 0`, "unrated": ""}[r.URL.Query().Get("title")]
			_, _ = fmt.Fprintf(w, `{"MediaContainer": {"Metadata": [{"ratingKey": "%s"%s, "Media": [{"Part": [{"file": "/music/x.flac"}]}]}]}}`,
				r.URL.Query().Get("title"), rating)
		case "/:/rate":
			rated = append(rated, r.URL.Query().Get("key"))
		}
	}))
	defer plex.Close()
	c := New(plex.URL, "token", "1", plex.Client())
	for title, wantRated := range map[string]bool{"rated": false, "cleared": true, "unrated": true} {
		didRate, err := c.RateUnlessRated(t.Context(), "/music/x.flac", title, 8)
		if err != nil || didRate != wantRated {
			t.Errorf("%s: rated %v, %v; want %v", title, didRate, err, wantRated)
		}
	}
	if len(rated) != 2 {
		t.Errorf("rated %v, want only the unrated two", rated)
	}
}
