// Package server serves slurparr's one page and the htmx fragments it swaps in.
package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/KeesTucker/slurparr/internal/musicbrainz"
	"github.com/KeesTucker/slurparr/internal/slurp"
)

type Server struct {
	Slurper   *slurp.Slurper
	Templates fs.FS
	Static    fs.FS
	Log       *slog.Logger
	// Context is what background work (the adopt pass) runs under.
	Context context.Context

	pages        *template.Template
	mu           sync.Mutex
	spotifyLogin spotifyLogin
}

// spotifyLogin is a Spotify login started on the page, which its callback must match.
type spotifyLogin struct {
	State string
	Until time.Time
}

func (s *Server) Handler() (http.Handler, error) {
	pages, err := template.New("").Funcs(funcs).ParseFS(s.Templates, "*.gohtml")
	if err != nil {
		return nil, err
	}
	s.pages = pages
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.page)
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(s.Static)))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("GET /search", s.search)
	mux.HandleFunc("GET /artists/{id}", s.artist)
	mux.HandleFunc("POST /songs", s.addSong)
	mux.HandleFunc("POST /albums", s.addAlbum)
	mux.HandleFunc("GET /queue", s.queue)
	mux.HandleFunc("GET /jobs/{id}/choose", s.choose)
	mux.HandleFunc("POST /jobs/{id}/pick", s.pick)
	mux.HandleFunc("POST /jobs/{id}/retry", s.jobAction((*slurp.Slurper).Retry))
	mux.HandleFunc("POST /jobs/{id}/remove", s.jobAction((*slurp.Slurper).Remove))
	mux.HandleFunc("POST /jobs/clear-done", s.clearDone)
	mux.HandleFunc("POST /jobs/retry-failed", s.retryFailed)
	mux.HandleFunc("POST /jobs/retry-waiting", s.retryWaiting)
	mux.HandleFunc("GET /library/songs", s.librarySongs)
	mux.HandleFunc("POST /library/wrong-song", s.wrongSong)
	mux.HandleFunc("POST /library/delete", s.deleteSong)
	mux.HandleFunc("GET /spotify", s.spotify)
	mux.HandleFunc("GET /spotify/link", s.linkSpotify)
	mux.HandleFunc("GET /spotify/callback", s.spotifyCallback)
	mux.HandleFunc("POST /spotify/sync", s.syncLikedSongs)
	mux.HandleFunc("POST /spotify/unlink", s.unlinkSpotify)
	mux.HandleFunc("GET /library", s.library)
	mux.HandleFunc("POST /library/adopt", s.adopt)
	return mux, nil
}

func (s *Server) render(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.pages.ExecuteTemplate(w, name, data); err != nil {
		s.Log.Error("rendering", "template", name, "err", err)
	}
}

func (s *Server) fail(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK) // htmx only swaps 2xx; the message is the content
	s.render(w, "error", err.Error())
}

func (s *Server) page(w http.ResponseWriter, _ *http.Request) {
	s.render(w, "page", nil)
}

// searchResults is what the search fragment shows for one kind of search.
type searchResults struct {
	Kind       string
	Query      string
	Recordings []songResult
	Groups     []musicbrainz.ReleaseGroup
	Artists    []musicbrainz.Artist
	Artist     string
}

type songResult struct {
	musicbrainz.Recording
	Release     musicbrainz.Release
	IsInLibrary bool
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	kind := r.URL.Query().Get("kind")
	if kind == "library" {
		s.render(w, "library-songs", s.findInLibrary(query))
		return
	}
	results := searchResults{Kind: kind, Query: query}
	if query == "" {
		s.render(w, "results", results)
		return
	}
	var err error
	mb := s.Slurper.MusicBrainz
	switch kind {
	case "albums":
		results.Groups, err = mb.SearchAlbums(r.Context(), query)
	case "artists":
		results.Artists, err = mb.SearchArtists(r.Context(), query, 15)
	default:
		results.Kind = "songs"
		var recordings []musicbrainz.Recording
		recordings, err = mb.SearchSongs(r.Context(), query)
		for _, rec := range recordings {
			_, isInLibrary := s.Slurper.Library.Has(rec.ID)
			results.Recordings = append(results.Recordings, songResult{rec, firstStudioRelease(rec), isInLibrary})
		}
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, "results", results)
}

// firstStudioRelease is the release a search result shows the song on.
func firstStudioRelease(rec musicbrainz.Recording) musicbrainz.Release {
	releases := append([]musicbrainz.Release(nil), rec.Releases...)
	sort.SliceStable(releases, func(i, j int) bool {
		a, b := releases[i], releases[j]
		aStudio, bStudio := len(a.ReleaseGroup.SecondaryTypes) == 0, len(b.ReleaseGroup.SecondaryTypes) == 0
		if aStudio != bStudio {
			return aStudio
		}
		return a.Date != "" && (b.Date == "" || a.Date < b.Date)
	})
	if len(releases) == 0 {
		return musicbrainz.Release{}
	}
	return releases[0]
}

func (s *Server) artist(w http.ResponseWriter, r *http.Request) {
	groups, err := s.Slurper.MusicBrainz.ArtistReleaseGroups(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, "results", searchResults{Kind: "albums", Groups: groups, Artist: r.URL.Query().Get("name")})
}

func (s *Server) addSong(w http.ResponseWriter, r *http.Request) {
	_, err := s.Slurper.AddSong(r.FormValue("recording"), r.FormValue("title"), r.FormValue("artist"), slurp.FromSearch, false)
	s.renderAdded(w, err)
}

func (s *Server) addAlbum(w http.ResponseWriter, r *http.Request) {
	_, err := s.Slurper.AddAlbum(r.FormValue("group"), r.FormValue("title"), r.FormValue("artist"))
	s.renderAdded(w, err)
}

func (s *Server) renderAdded(w http.ResponseWriter, err error) {
	switch {
	case slurp.IsAlreadyQueued(err):
		s.render(w, "added", "Already queued")
	case err != nil:
		s.fail(w, err)
	default:
		w.Header().Set("HX-Trigger", "queue-changed")
		s.render(w, "added", "Queued")
	}
}

// shownPerPage is each list's page, so a 2500-song import doesn't make the
// queue a megabyte every poll.
const shownPerPage = 25

// queueView splits the jobs for the queue fragment, newest first. Jobs
// waiting on a pick aren't paged: they wait on Kees.
type queueView struct {
	Choosing             []slurp.Job
	Active, Failed, Done listPage
	// RatingsWaitOn is the oldest like on its way while any rating waits on it, so a song stuck ahead shows by name.
	RatingsWaitOn *slurp.Job
}

// listPage is one page of a list. Name is the form field its page number
// goes back in, as name_page.
type listPage struct {
	Name                   string
	Jobs                   []slurp.Job
	Count, Page, PageCount int
}

func (p listPage) Previous() int { return p.Page - 1 }
func (p listPage) Next() int     { return p.Page + 1 }

// pageOf is the asked page of jobs, the nearest one there is when the list
// has shrunk under it.
func pageOf(name string, jobs []slurp.Job, askedPage int) listPage {
	pageCount := max((len(jobs)+shownPerPage-1)/shownPerPage, 1)
	page := min(max(askedPage, 1), pageCount)
	first := (page - 1) * shownPerPage
	last := min(first+shownPerPage, len(jobs))
	return listPage{Name: name, Jobs: jobs[first:last], Count: len(jobs), Page: page, PageCount: pageCount}
}

func (s *Server) queue(w http.ResponseWriter, r *http.Request) {
	jobs := append([]slurp.Job(nil), s.Slurper.Store.Get().Jobs...)
	sort.SliceStable(jobs, func(i, j int) bool { return jobs[i].Changed.After(jobs[j].Changed) })
	var choosing, active, failed, done []slurp.Job
	var ratingsWaitOn *slurp.Job
	oldestLike, hasOldestLike := slurp.OldestLikeOnItsWay(jobs)
	for _, j := range jobs {
		isWaitingOnOldestLike := j.Stage == slurp.StageRating && strings.HasPrefix(j.Note, "rating after ") &&
			hasOldestLike && oldestLike.ID != j.ID
		if isWaitingOnOldestLike {
			ratingsWaitOn = &oldestLike
		}
		switch j.Stage {
		case slurp.StageChoosing:
			choosing = append(choosing, j)
		case slurp.StageFailed:
			failed = append(failed, j)
		case slurp.StageDone:
			done = append(done, j)
		default:
			active = append(active, j)
		}
	}
	askedPage := func(name string) int {
		page, _ := strconv.Atoi(r.FormValue(name + "_page"))
		return page
	}
	s.render(w, "queue", queueView{
		Choosing:      choosing,
		Active:        pageOf("active", active, askedPage("active")),
		Failed:        pageOf("failed", failed, askedPage("failed")),
		Done:          pageOf("done", done, askedPage("done")),
		RatingsWaitOn: ratingsWaitOn,
	})
}

func (s *Server) choose(w http.ResponseWriter, r *http.Request) {
	job, ok := s.Slurper.Store.Get().Job(r.PathValue("id"))
	if !ok {
		s.fail(w, fmt.Errorf("no such job"))
		return
	}
	s.render(w, "choose", job)
}

func (s *Server) pick(w http.ResponseWriter, r *http.Request) {
	candidate, _ := strconv.Atoi(r.FormValue("candidate"))
	if err := s.Slurper.Pick(r.Context(), r.PathValue("id"), candidate); err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("HX-Trigger", "queue-changed")
}

func (s *Server) jobAction(action func(*slurp.Slurper, string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := action(s.Slurper, r.PathValue("id")); err != nil {
			s.fail(w, err)
			return
		}
		s.queue(w, r)
	}
}

func (s *Server) clearDone(w http.ResponseWriter, r *http.Request) {
	if err := s.Slurper.ClearFinished(); err != nil {
		s.fail(w, err)
		return
	}
	s.queue(w, r)
}

func (s *Server) retryFailed(w http.ResponseWriter, r *http.Request) {
	if err := s.Slurper.RetryFailed(); err != nil {
		s.fail(w, err)
		return
	}
	s.queue(w, r)
}

func (s *Server) retryWaiting(w http.ResponseWriter, r *http.Request) {
	if err := s.Slurper.RetryWaiting(); err != nil {
		s.fail(w, err)
		return
	}
	s.queue(w, r)
}

// librarySongsView is a search of the library's files.
type librarySongsView struct {
	Query string
	Songs []librarySong
}

type librarySong struct {
	Path, RelativePath, Title, Artist string
}

func (s *Server) librarySongs(w http.ResponseWriter, r *http.Request) {
	s.render(w, "library-songs", s.findInLibrary(strings.TrimSpace(r.URL.Query().Get("q"))))
}

func (s *Server) findInLibrary(query string) librarySongsView {
	view := librarySongsView{Query: query}
	for _, song := range s.Slurper.Library.Search(query) {
		view.Songs = append(view.Songs, librarySong{song.Path, song.RelativePath(s.Slurper.Library.Root), song.Title, song.Artist})
	}
	return view
}

func (s *Server) deleteSong(w http.ResponseWriter, r *http.Request) {
	if err := s.Slurper.DeleteSong(r.Context(), r.FormValue("path")); err != nil {
		s.fail(w, err)
		return
	}
	s.render(w, "added", "Deleted")
}

func (s *Server) wrongSong(w http.ResponseWriter, r *http.Request) {
	if err := s.Slurper.WrongSong(r.Context(), r.FormValue("path")); err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("HX-Trigger", "queue-changed")
	s.render(w, "added", "Deleted, getting it again")
}

// spotifyView is the liked songs card: whether the app's set up and linked, and how the last sync went.
type spotifyView struct {
	IsSetUp  bool
	IsLinked bool
	SyncedAt time.Time
	Seen     int
	Problem  string
}

func (s *Server) spotify(w http.ResponseWriter, _ *http.Request) {
	link := s.Slurper.Store.Get().Spotify
	s.render(w, "spotify", spotifyView{
		IsSetUp: s.Slurper.Spotify != nil, IsLinked: link.IsLinked(),
		SyncedAt: link.SyncedAt, Seen: len(link.Seen), Problem: link.Problem,
	})
}

// spotifyLoginLasts is how long a login started on the page can come back.
const spotifyLoginLasts = 10 * time.Minute

// linkSpotify sends the browser to Spotify's login, with a state the callback must bring back so no other site can
// link an account of its own.
func (s *Server) linkSpotify(w http.ResponseWriter, r *http.Request) {
	if s.Slurper.Spotify == nil {
		http.Error(w, "set SPOTIFY_CLIENT_ID, SPOTIFY_CLIENT_SECRET and SPOTIFY_REDIRECT_URL first", http.StatusNotFound)
		return
	}
	stateBytes := make([]byte, 16)
	if _, err := rand.Read(stateBytes); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	state := hex.EncodeToString(stateBytes)
	s.mu.Lock()
	s.spotifyLogin = spotifyLogin{State: state, Until: time.Now().Add(spotifyLoginLasts)}
	s.mu.Unlock()
	http.Redirect(w, r, s.Slurper.Spotify.AuthorizeURL(state), http.StatusFound)
}

func (s *Server) spotifyCallback(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	login := s.spotifyLogin
	s.spotifyLogin = spotifyLogin{}
	s.mu.Unlock()
	query := r.URL.Query()
	isLoginOurs := login.State != "" && query.Get("state") == login.State && time.Now().Before(login.Until)
	if s.Slurper.Spotify == nil || !isLoginOurs {
		http.Error(w, "that Spotify login wasn't started here, or took too long: link it again from the page", http.StatusBadRequest)
		return
	}
	if refusal := query.Get("error"); refusal != "" {
		http.Error(w, "Spotify said: "+refusal, http.StatusBadRequest)
		return
	}
	if err := s.Slurper.LinkSpotify(r.Context(), query.Get("code")); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

func (s *Server) syncLikedSongs(w http.ResponseWriter, r *http.Request) {
	if err := s.Slurper.SyncLikedSongsNow(); err != nil {
		s.fail(w, err)
		return
	}
	s.spotify(w, r)
}

func (s *Server) unlinkSpotify(w http.ResponseWriter, r *http.Request) {
	if err := s.Slurper.UnlinkSpotify(); err != nil {
		s.fail(w, err)
		return
	}
	s.spotify(w, r)
}

type libraryView struct {
	IsIndexed bool
	Untagged  int
	Adopt     slurp.Adopt
}

func (s *Server) library(w http.ResponseWriter, _ *http.Request) {
	isIndexed, untagged := s.Slurper.LibraryStatus()
	s.render(w, "library", libraryView{isIndexed, len(untagged), s.Slurper.Store.Get().Adopt})
}

func (s *Server) adopt(w http.ResponseWriter, r *http.Request) {
	if err := s.Slurper.StartAdopt(s.Context); err != nil {
		s.fail(w, err)
		return
	}
	s.library(w, r)
}

var funcs = template.FuncMap{
	"minutes": func(ms int) string {
		if ms == 0 {
			return ""
		}
		seconds := (ms + 500) / 1000
		return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
	},
	"percent": func(f float64) int { return int(f * 100) },
	"share": func(part, whole int) int {
		if whole == 0 {
			return 0
		}
		return part * 100 / whole
	},
	"ago": func(t time.Time) string {
		d := time.Since(t)
		switch {
		case d < time.Minute:
			return "just now"
		case d < time.Hour:
			return fmt.Sprintf("%dm ago", int(d.Minutes()))
		case d < 48*time.Hour:
			return fmt.Sprintf("%dh ago", int(d.Hours()))
		}
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	},
	"until": func(t time.Time) string {
		d := time.Until(t)
		switch {
		case d < time.Minute:
			return "now"
		case d < time.Hour:
			return fmt.Sprintf("in %dm", int(d.Minutes()))
		}
		return fmt.Sprintf("in %dh", int(d.Hours()))
	},
	"trackCount": func(j slurp.Job) int { return len(j.Tracks) },
	"stageLabel": func(s slurp.Stage) string {
		return map[slurp.Stage]string{
			slurp.StageFinding: "Finding", slurp.StageSearching: "Searching", slurp.StageChoosing: "Pick a folder",
			slurp.StageDownloading: "Downloading", slurp.StageFiling: "Filing", slurp.StageRating: "Rating",
			slurp.StageDone: "Done", slurp.StageFailed: "Failed",
		}[s]
	},
	"folderName": func(dir string) string { return dir[strings.LastIndex(dir, `\`)+1:] },
	"add":        func(a, b int) int { return a + b },
}
