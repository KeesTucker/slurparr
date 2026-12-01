package plex

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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

// TestATitleSpelledAnotherWayIsFoundByItsLongestWord is Plex on 2026-12-02: its title has a curly apostrophe, and
// searching Spotify's straight one found nothing.
func TestATitleSpelledAnotherWayIsFoundByItsLongestWord(t *testing.T) {
	const plexTitle = "I’m Waiting for the Man"
	const file = "/data/music/The Velvet Underground/The Velvet Underground & Nico (2012)/02 - I’m Waiting for the Man.flac"
	var rated []string
	plex := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/library/sections/1/all":
			isTitleInPlexTitle := strings.Contains(strings.ToLower(plexTitle), strings.ToLower(r.URL.Query().Get("title")))
			if !isTitleInPlexTitle {
				_, _ = io.WriteString(w, `{"MediaContainer": {}}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"MediaContainer": {"Metadata": [{"ratingKey": "velvet", "Media": [{"Part": [{"file": %q}]}]}]}}`, file)
		case "/:/rate":
			rated = append(rated, r.URL.Query().Get("key"))
		}
	}))
	defer plex.Close()
	c := New(plex.URL, "token", "1", plex.Client())
	if didRate, err := c.RateUnlessRated(t.Context(), file, "I'm Waiting For The Man", 8); err != nil || !didRate || len(rated) != 1 {
		t.Errorf("rated %v, %v, %v", didRate, err, rated)
	}
}
