package server

import (
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KeesTucker/slurparr/internal/library"
	"github.com/KeesTucker/slurparr/internal/match"
	"github.com/KeesTucker/slurparr/internal/slskd"
	"github.com/KeesTucker/slurparr/internal/slurp"
	"github.com/KeesTucker/slurparr/internal/spotify"
	"github.com/KeesTucker/slurparr/web"
)

// TestQueuePagesListsAndKeepsAPageInRange shows the asked page of a long list, and the last one for a page past it.
func TestQueuePagesListsAndKeepsAPageInRange(t *testing.T) {
	store, err := slurp.OpenStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	_ = store.Update(func(st slurp.State) slurp.State {
		for i := range 60 {
			st = st.WithJob(slurp.Job{ID: fmt.Sprintf("done-%02d", i), Stage: slurp.StageDone, Title: fmt.Sprintf("Song %02d", i), Changed: now.Add(-time.Duration(i) * time.Minute)})
		}
		return st
	})
	templates, _ := fs.Sub(web.Files, "templates")
	static, _ := fs.Sub(web.Files, "static")
	s := &Server{Slurper: &slurp.Slurper{Store: store, Library: library.New(t.TempDir())}, Templates: templates, Static: static, Log: slog.New(slog.DiscardHandler), Context: t.Context()}
	h, err := s.Handler()
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string][]string{
		"/queue":             {"Page 1 of 3", "Song 00", "Song 24"},
		"/queue?done_page=2": {"Page 2 of 3", "Song 25", "Song 49"},
		"/queue?done_page=9": {"Page 3 of 3", "Song 50", "Song 59"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		body := rec.Body.String()
		for _, text := range want {
			if !strings.Contains(body, text) {
				t.Errorf("%s: no %q", path, text)
			}
		}
	}
}

// On 2026-12-02 Done stopped filling for half an hour with every rating saying only "rating after older likes".
func TestTheQueueNamesTheLikeRatingsWaitOn(t *testing.T) {
	store, _ := slurp.OpenStore(filepath.Join(t.TempDir(), "state.json"))
	now := time.Now()
	_ = store.Update(func(st slurp.State) slurp.State {
		return st.WithJob(slurp.Job{ID: "older", Stage: slurp.StageSearching, Title: "I Don't Mind", Artist: "FNKHOUSER", ShouldRate: true, Lookup: &slurp.Lookup{LikedAt: now.Add(-time.Hour)}}).
			WithJob(slurp.Job{ID: "newer", Stage: slurp.StageRating, Title: "The Siren", Note: "rating after older likes", ShouldRate: true, Lookup: &slurp.Lookup{LikedAt: now}})
	})
	templates, _ := fs.Sub(web.Files, "templates")
	static, _ := fs.Sub(web.Files, "static")
	s := &Server{Slurper: &slurp.Slurper{Store: store, Library: library.New(t.TempDir())}, Templates: templates, Static: static, Log: slog.New(slog.DiscardHandler), Context: t.Context()}
	h, _ := s.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/queue", nil))
	if body := rec.Body.String(); !strings.Contains(body, "Ratings wait on <strong>I Don&#39;t Mind</strong> by FNKHOUSER") {
		t.Errorf("no blocker named in %s", body)
	}
}

// TestSpotifyCallbackNeedsItsOwnLogin links nothing from a login the page didn't start, and sends its own to
// Spotify with a state the callback then takes.
func TestSpotifyCallbackNeedsItsOwnLogin(t *testing.T) {
	store, err := slurp.OpenStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	templates, _ := fs.Sub(web.Files, "templates")
	static, _ := fs.Sub(web.Files, "static")
	client := spotify.New("app", "shh", "https://slurp.example/spotify/callback", nil)
	s := &Server{Slurper: &slurp.Slurper{Store: store, Spotify: client}, Templates: templates, Static: static, Log: slog.New(slog.DiscardHandler), Context: t.Context()}
	h, err := s.Handler()
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		return rec
	}
	if rec := get("/spotify/callback?code=c&state=forged"); rec.Code != http.StatusBadRequest {
		t.Errorf("a forged login got %d", rec.Code)
	}
	login := get("/spotify/link")
	to, _ := url.Parse(login.Header().Get("Location"))
	if login.Code != http.StatusFound || to.Host != "accounts.spotify.com" || to.Query().Get("state") == "" {
		t.Errorf("link sent %d to %s", login.Code, to)
	}
	if store.Get().Spotify.IsLinked() {
		t.Error("linked without a code")
	}
}

// TestPagesRender renders the page and the queue with a job in every stage,
// so a template mistake fails here and not in the browser.
func TestPagesRender(t *testing.T) {
	store, err := slurp.OpenStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	candidate := match.Candidate{Username: "peer", Directory: `a\b`, Files: map[int]slskd.File{0: {Filename: `a\b\01 - x.flac`}}}
	_ = store.Update(func(st slurp.State) slurp.State {
		for i, stage := range []slurp.Stage{slurp.StageFinding, slurp.StageChoosing, slurp.StageDownloading, slurp.StageFailed, slurp.StageDone} {
			job := slurp.Job{ID: string(stage), Stage: stage, Title: "Title & <b>", Artist: "Artist", From: "Search", Changed: now.Add(time.Duration(i) * time.Second), ShouldRate: i == 2}
			job.Candidates = []match.Candidate{candidate}
			job.Download = &slurp.Download{Candidate: candidate, TotalBytes: 10, Bytes: 5}
			st = st.WithJob(job)
		}
		return st
	})
	templates, _ := fs.Sub(web.Files, "templates")
	static, _ := fs.Sub(web.Files, "static")
	s := &Server{Slurper: &slurp.Slurper{Store: store, Library: library.New(t.TempDir())}, Templates: templates, Static: static, Log: slog.New(slog.DiscardHandler), Context: t.Context()}
	h, err := s.Handler()
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"/":                          "slurparr",
		"/queue":                     "Pick a folder",
		"/jobs/choosing/choose":      "01 - x.flac",
		"/library":                   "Library",
		"/spotify":                   "SPOTIFY_CLIENT_ID",
		"/library/songs?q=zzz":       "Nothing in the library matches",
		"/search?kind=library&q=zzz": "Nothing in the library matches",
		"/static/htmx.min.js":        "htmx",
		"/static/sections.js":        "folded-sections",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("%s: %d, no %q in %.300s", path, rec.Code, want, body)
		}
		if strings.Contains(body, "<b>") {
			t.Errorf("%s: a title went out unescaped", path)
		}
	}
}
