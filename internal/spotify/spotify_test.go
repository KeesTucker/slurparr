package spotify

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
)

// fakeSpotify likes songs 1 to likedCount, newest first, two a page. It swaps the refresh token on each refresh.
func fakeSpotify(t *testing.T, likedCount int, pagesRead *int) *httptest.Server {
	t.Helper()
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/token":
			id, secret, _ := r.BasicAuth()
			if id != "app" || secret != "shh" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = fmt.Fprint(w, `{"error": "invalid_client"}`)
				return
			}
			_ = r.ParseForm()
			answer := map[string]string{"access_token": "access"}
			switch r.Form.Get("grant_type") {
			case "authorization_code":
				answer["refresh_token"] = "refresh-1"
			case "refresh_token":
				answer["refresh_token"] = r.Form.Get("refresh_token") + "-swapped"
			}
			_ = json.NewEncoder(w).Encode(answer)
		case "/v1/me/tracks":
			if r.Header.Get("Authorization") != "Bearer access" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			*pagesRead++
			offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
			var items []map[string]any
			for n := likedCount - offset; n > likedCount-offset-2 && n > 0; n-- {
				items = append(items, map[string]any{"track": map[string]any{
					"name": fmt.Sprintf("song %d", n), "uri": fmt.Sprintf("spotify:track:%d", n),
					"album":   map[string]string{"name": "album"},
					"artists": []map[string]string{{"name": "Yeat"}, {"name": "Drake"}},
				}})
			}
			next := ""
			if offset+2 < likedCount {
				next = server.URL + "/v1/me/tracks?" + url.Values{"offset": {strconv.Itoa(offset + 2)}}.Encode()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "next": next})
		}
	}))
	return server
}

func testClient(server *httptest.Server) *Client {
	c := New("app", "shh", "https://slurp.example/spotify/callback", server.Client())
	c.AccountsURL, c.APIURL = server.URL, server.URL
	return c
}

func TestLinkGetsARefreshToken(t *testing.T) {
	var pages int
	server := fakeSpotify(t, 0, &pages)
	defer server.Close()
	token, err := testClient(server).Link(t.Context(), "code")
	if err != nil || token != "refresh-1" {
		t.Fatalf("Link = %q, %v", token, err)
	}
}

func TestLikedSongsReadsEveryPageTheFirstTime(t *testing.T) {
	var pages int
	server := fakeSpotify(t, 5, &pages)
	defer server.Close()
	tracks, token, err := testClient(server).LikedSongs(t.Context(), "refresh-1", func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	if len(tracks) != 5 || pages != 3 {
		t.Errorf("%d songs over %d pages, want 5 over 3", len(tracks), pages)
	}
	if tracks[0].URI != "spotify:track:5" || tracks[0].Artist != "Yeat,Drake" || tracks[0].Title != "song 5" {
		t.Errorf("newest song %+v", tracks[0])
	}
	if token != "refresh-1-swapped" {
		t.Errorf("kept refresh token %q, want Spotify's new one", token)
	}
}

func TestLikedSongsStopsAtAPageItHasSeen(t *testing.T) {
	var pages int
	server := fakeSpotify(t, 9, &pages)
	defer server.Close()
	seenBefore := map[string]bool{}
	for n := 1; n <= 7; n++ {
		seenBefore[fmt.Sprintf("spotify:track:%d", n)] = true
	}
	tracks, _, err := testClient(server).LikedSongs(t.Context(), "refresh-1", func(uri string) bool { return seenBefore[uri] })
	if err != nil {
		t.Fatal(err)
	}
	if pages != 2 {
		t.Errorf("read %d pages, want 2: the new page, then one all seen", pages)
	}
	if len(tracks) != 4 {
		t.Errorf("%d songs read", len(tracks))
	}
}

func TestABadSecretSaysWhy(t *testing.T) {
	var pages int
	server := fakeSpotify(t, 1, &pages)
	defer server.Close()
	c := testClient(server)
	c.Secret = "wrong"
	if _, _, err := c.LikedSongs(t.Context(), "refresh-1", func(string) bool { return false }); err == nil {
		t.Fatal("no error for a bad secret")
	}
}

func TestAuthorizeURLAsksOnlyToReadTheLibrary(t *testing.T) {
	link, _ := url.Parse(New("app", "shh", "https://slurp.example/spotify/callback", nil).AuthorizeURL("st"))
	query := link.Query()
	if query.Get("scope") != "user-library-read" || query.Get("state") != "st" || query.Get("redirect_uri") != "https://slurp.example/spotify/callback" {
		t.Errorf("authorize URL %s", link)
	}
}
