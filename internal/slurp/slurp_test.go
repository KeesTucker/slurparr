package slurp

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KeesTucker/slurparr/internal/acoustid"
	"github.com/KeesTucker/slurparr/internal/library"
	"github.com/KeesTucker/slurparr/internal/listenbrainz"
	"github.com/KeesTucker/slurparr/internal/match"
	"github.com/KeesTucker/slurparr/internal/musicbrainz"
	plexclient "github.com/KeesTucker/slurparr/internal/plex"
	"github.com/KeesTucker/slurparr/internal/slskd"
	"github.com/KeesTucker/slurparr/internal/spotify"
	"github.com/KeesTucker/slurparr/internal/tag"
)

const peerFile = `@@music\Yeat\2093 (2024)\03 - ILUV.flac`

// fakeMusicBrainz knows one recording on one album, with no cover.
func fakeMusicBrainz(t *testing.T) *httptest.Server {
	release := map[string]any{
		"id": "rel-1", "title": "2093", "status": "Official", "date": "2024-02-16",
		"artist-credit": []any{map[string]any{"name": "Yeat", "artist": map[string]any{"id": "art-1", "name": "Yeat"}}},
		"release-group": map[string]any{"id": "rg-1", "primary-type": "Album"},
		"media": []any{map[string]any{"position": 1, "track-count": 22, "tracks": []any{
			map[string]any{"id": "trk-3", "position": 3, "title": "ILUV", "length": 1000, "recording": map[string]any{"id": "rec-1"}},
		}}},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ws/2/recording/rec-1", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "rec-1", "releases": []any{release}})
	})
	mux.HandleFunc("GET /ws/2/release/rel-1", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(release)
	})
	mux.HandleFunc("GET /ws/2/recording", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"recordings": []any{map[string]any{
			"id": "rec-1", "title": "ILUV", "releases": []any{release},
			"artist-credit": []any{map[string]any{"name": "Yeat", "artist": map[string]any{"name": "Yeat"}}},
		}}})
	})
	mux.HandleFunc("/release/", http.NotFound)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// fakeSlskd finds one peer with the song and "downloads" it by copying audio
// into the batch's destination, as slskd and then Syncthing would.
func fakeSlskd(t *testing.T, audio, downloadsDir string) *httptest.Server {
	info, err := os.Stat(audio)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v0/searches", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"id": "s-1"}`)
	})
	mux.HandleFunc("GET /api/v0/searches/s-1", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"isComplete": true}`)
	})
	mux.HandleFunc("GET /api/v0/searches/s-1/responses", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]slskd.Response{{
			Username: "peer", HasFreeUploadSlot: true,
			Files: []slskd.File{{Filename: peerFile, Size: info.Size(), LengthSeconds: 1}},
		}})
	})
	mux.HandleFunc("DELETE /api/v0/searches/s-1", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("POST /api/v0/transfers/downloads/batches", func(w http.ResponseWriter, r *http.Request) {
		var batch struct {
			Options struct {
				Destination string `json:"destination"`
			} `json:"options"`
		}
		_ = json.NewDecoder(r.Body).Decode(&batch)
		dir := filepath.Join(downloadsDir, batch.Options.Destination)
		data, _ := os.ReadFile(audio)
		_ = os.MkdirAll(dir, 0o755)
		// slskd swapped the colon-free name for a sanitised one; matching is by size.
		_ = os.WriteFile(filepath.Join(dir, "03 - ILUV (sanitised).flac"), data, 0o644)
		w.WriteHeader(http.StatusCreated)
	})
	mux.HandleFunc("GET /api/v0/transfers/downloads/peer", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"directories": []any{map[string]any{"files": []any{
			map[string]any{"filename": peerFile, "state": "Completed, Succeeded", "bytesTransferred": info.Size()},
		}}}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestSongGoesFromSearchToLibrary(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	dir := t.TempDir()
	audio := filepath.Join(dir, "peer.flac")
	out, err := exec.CommandContext(t.Context(), "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "anullsrc", "-t", "1", audio).CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg: %v: %s", err, out)
	}
	downloads, libraryDir := filepath.Join(dir, "downloads"), filepath.Join(dir, "music")
	store, err := OpenStore(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	mb := fakeMusicBrainz(t)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	s := &Slurper{
		Store:       store,
		Library:     library.New(libraryDir),
		MusicBrainz: musicbrainz.New(mb.URL, nil).WithCoverArtBase(mb.URL),
		Slskd:       slskd.New(fakeSlskd(t, audio, downloads).URL, "key", nil),
		Config:      Config{DownloadsDir: downloads},
		Log:         slog.New(slog.DiscardHandler),
		Now:         func() time.Time { return now },
	}

	job, err := s.AddSong("rec-1", "ILUV", "Yeat", FromSearch, false)
	if err != nil {
		t.Fatal(err)
	}
	for range 10 {
		job, _ = store.Get().Job(job.ID)
		if !job.Stage.IsActive() {
			break
		}
		now = now.Add(time.Minute)
		s.step(t.Context(), job)
	}
	if job.Stage != StageDone {
		t.Fatalf("stage %s (%s)", job.Stage, job.Note)
	}
	want := filepath.Join(libraryDir, "Yeat", "2093 (2024)", "03 - ILUV.flac")
	if job.Tracks[0].Path != want {
		t.Fatalf("filed at %s, want %s", job.Tracks[0].Path, want)
	}
	ids, err := tag.Read(want)
	if err != nil || ids != (tag.IDs{RecordingID: "rec-1", ReleaseID: "rel-1", Title: "ILUV", Artist: "Yeat"}) {
		t.Errorf("tags %+v, %v", ids, err)
	}
	if path, has := s.Library.Has("rec-1"); !has || path != want {
		t.Errorf("library index has %q, %v", path, has)
	}
}

func TestWrongSongDeletesTheFileAndSearchesAgainWithoutItsFolder(t *testing.T) {
	libraryDir := t.TempDir()
	filed := filepath.Join(libraryDir, "Sad Night Dynamite", "Killshot.mp3")
	_ = os.MkdirAll(filepath.Dir(filed), 0o755)
	_ = os.WriteFile(filed, []byte("house music"), 0o644)
	lib := library.New(libraryDir)
	if _, err := lib.Index(); err != nil {
		t.Fatal(err)
	}
	store, _ := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	s := &Slurper{Store: store, Library: lib, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }}
	job := newJob(FromLikedSongs, now)
	job.Stage, job.ShouldRate, job.Title = StageDone, true, "Killshot"
	job.Tracks = []WantedTrack{{Tags: tag.Tags{Title: "Killshot"}, Path: filed, IsRated: true}}
	job.Download = &Download{Candidate: match.Candidate{Username: "liar", Directory: `music\house`}}
	_ = store.Update(func(st State) State { return st.WithJob(job) })

	if err := s.WrongSong(t.Context(), filed); err != nil {
		t.Fatal(err)
	}
	got, _ := store.Get().Job(job.ID)
	// It's looked up from scratch, so a wrong release (Killshot's compilation) is picked again under the new rules.
	if got.Stage != StageFinding || len(got.Tried) != 1 || len(got.Tracks) != 0 {
		t.Errorf("stage %s, tried %v, tracks %+v", got.Stage, got.Tried, got.Tracks)
	}
	if _, err := os.Stat(filed); !os.IsNotExist(err) {
		t.Error("the wrong file is still there")
	}
	if len(store.Get().Jobs) != 1 {
		t.Errorf("%d jobs, want the old one sent back", len(store.Get().Jobs))
	}
}

func TestDeleteSongDeletesWithoutGettingItAgain(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	libraryDir := t.TempDir()
	filed := filepath.Join(libraryDir, "Gorillaz", "Aries.flac")
	_ = os.MkdirAll(filepath.Dir(filed), 0o755)
	out, err := exec.CommandContext(t.Context(), "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "anullsrc", "-t", "1",
		"-metadata", "title=Aries", "-metadata", "artist=Gorillaz", filed).CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg: %v: %s", err, out)
	}
	lib := library.New(libraryDir)
	_, _ = lib.Index()
	store, _ := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	s := &Slurper{Store: store, Library: lib, Log: slog.New(slog.DiscardHandler), Now: time.Now}
	if err := s.DeleteSong(t.Context(), filed); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filed); !os.IsNotExist(err) {
		t.Error("the file is still there")
	}
	if jobs := store.Get().Jobs; len(jobs) != 0 {
		t.Errorf("queued %d jobs, want none", len(jobs))
	}
}

func TestWrongSongQueuesAFileNoJobFiled(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	libraryDir := t.TempDir()
	filed := filepath.Join(libraryDir, "Gorillaz", "Aries.flac")
	_ = os.MkdirAll(filepath.Dir(filed), 0o755)
	out, err := exec.CommandContext(t.Context(), "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "anullsrc", "-t", "1",
		"-metadata", "title=Aries", "-metadata", "artist=Gorillaz", filed).CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg: %v: %s", err, out)
	}
	lib := library.New(libraryDir)
	_, _ = lib.Index()
	store, _ := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	s := &Slurper{Store: store, Library: lib, Log: slog.New(slog.DiscardHandler), Now: time.Now}
	if err := s.WrongSong(t.Context(), filed); err != nil {
		t.Fatal(err)
	}
	jobs := store.Get().Jobs
	if len(jobs) != 1 || jobs[0].Lookup == nil || jobs[0].Lookup.Title != "Aries" || jobs[0].From != FromWrongSong {
		t.Errorf("jobs %+v", jobs)
	}
}

func TestRetryWaitingSendsOnlyWaitingJobsBack(t *testing.T) {
	store, _ := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	s := &Slurper{Store: store, Now: time.Now}
	tracks := []WantedTrack{{Tags: tag.Tags{Title: "x"}}}
	_ = store.Update(func(st State) State {
		st = st.WithJob(Job{ID: "waiting", Stage: StageChoosing, Tracks: tracks, Candidates: []match.Candidate{{Username: "peer"}}})
		return st.WithJob(Job{ID: "failed", Stage: StageFailed, Tracks: tracks})
	})
	if err := s.RetryWaiting(); err != nil {
		t.Fatal(err)
	}
	waiting, _ := store.Get().Job("waiting")
	failed, _ := store.Get().Job("failed")
	if waiting.Stage != StageFinding || len(waiting.Candidates) != 0 || failed.Stage != StageFailed {
		t.Errorf("waiting %s, failed %s", waiting.Stage, failed.Stage)
	}
}

// TestAFileThatSoundsLikeAnotherSongIsDropped is Killshot by Sad Night Dynamite turning out to be house music.
func TestAFileThatSoundsLikeAnotherSongIsDropped(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	dir := t.TempDir()
	audio := filepath.Join(dir, "peer.flac")
	out, err := exec.CommandContext(t.Context(), "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "anullsrc", "-t", "1", audio).CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg: %v: %s", err, out)
	}
	fpcalc := filepath.Join(dir, "fpcalc")
	_ = os.WriteFile(fpcalc, []byte("#!/bin/sh\necho '{\"duration\": 1, \"fingerprint\": \"AQAAfake\"}'\n"), 0o755)
	acoustID := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"status": "ok", "results": [{"score": 0.97, "recordings": [{"id": "house", "title": "Deep Inside", "artists": [{"name": "Some DJ"}]}]}]}`)
	}))
	defer acoustID.Close()
	listener := acoustid.New("key", acoustID.Client())
	listener.BaseURL, listener.Fpcalc = acoustID.URL, fpcalc
	downloads := filepath.Join(dir, "downloads")
	store, _ := OpenStore(filepath.Join(dir, "state.json"))
	mb := fakeMusicBrainz(t)
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	s := &Slurper{
		Store: store, Library: library.New(filepath.Join(dir, "music")),
		MusicBrainz: musicbrainz.New(mb.URL, nil).WithCoverArtBase(mb.URL),
		Slskd:       slskd.New(fakeSlskd(t, audio, downloads).URL, "key", nil),
		AcoustID:    listener, Config: Config{DownloadsDir: downloads},
		Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return now },
	}
	job, _ := s.AddSong("rec-1", "ILUV", "Yeat", FromSearch, false)
	for range 10 {
		job, _ = store.Get().Job(job.ID)
		if len(job.Tried) > 0 || !job.Stage.IsActive() {
			break
		}
		now = now.Add(time.Minute)
		s.step(t.Context(), job)
	}
	if len(job.Tried) != 1 || job.Stage != StageSearching || !strings.Contains(job.Note, "really Deep Inside by Some DJ") {
		t.Errorf("stage %s, tried %v, note %q", job.Stage, job.Tried, job.Note)
	}
	if _, has := s.Library.Has("rec-1"); has {
		t.Error("the house track was filed")
	}
}

func TestSoundsLikeAnotherSongOnlyWhenNothingItSoundsLikeIsTheTrack(t *testing.T) {
	want := WantedTrack{Tags: tag.Tags{Title: "Killshot", Artist: "Sad Night Dynamite", RecordingID: "rec-killshot"}, ArtistFolder: "Sad Night Dynamite"}
	for name, c := range map[string]struct {
		soundsLike  []acoustid.Recording
		isOtherSong bool
	}{
		"unknown to AcoustID":                {nil, false},
		"the same recording":                 {[]acoustid.Recording{{ID: "rec-killshot", Title: "Killshot"}}, false},
		"another recording of it":            {[]acoustid.Recording{{ID: "single-edit", Title: "Killshot (feat. Nobody)", Artists: []string{"Sad Night Dynamite"}}}, false},
		"another artist's song of that name": {[]acoustid.Recording{{ID: "eminem", Title: "Killshot", Artists: []string{"Eminem"}}}, true},
		"house music":                        {[]acoustid.Recording{{ID: "house", Title: "Deep Inside", Artists: []string{"Some DJ"}}}, true},
	} {
		if _, isOther := soundsLikeAnotherSong(want, c.soundsLike); isOther != c.isOtherSong {
			t.Errorf("%s: another song %v", name, isOther)
		}
	}
}

// TestASongOnACompilationIsSearchedByItsOwnArtist is Killshot: filed under Various Artists, it searched "various
// artists killshot" and took a house track off another compilation.
func TestATitleOfSingleLettersIsSearchedByItsAlbum(t *testing.T) {
	song := Job{Tracks: []WantedTrack{{Tags: tag.Tags{Title: "I.M.G.", Album: "The Rise & Fall of Loverboy"}, ArtistFolder: "Sir Sly", SongArtist: "Sir Sly"}}}
	if got := searchText(song, false); got != "sir sly the rise and fall of loverboy" {
		t.Errorf("searched %q", got)
	}
}

func TestRetryForgetsTheTriedFoldersButTheDailyRetryKeepsThem(t *testing.T) {
	store, _ := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	s := &Slurper{Store: store, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }}
	job := newJob(FromLikedSongs, now)
	job.Stage, job.Note, job.Tried = StageFailed, noteNothingOnSoulseek, []string{`peer|m\Magic Whatever`}
	job.Tracks = []WantedTrack{{Tags: tag.Tags{Title: "Save This City"}, SongArtist: "Magic Whatever"}}
	job = job.unfound(now)
	_ = store.Update(func(st State) State { return st.WithJob(job) })

	now = now.Add(25 * time.Hour)
	s.searchAgainWhereDue()
	if got, _ := store.Get().Job(job.ID); len(got.Tried) != 1 {
		t.Errorf("the daily retry forgot the tried folders: %v", got.Tried)
	}
	_ = s.Retry(job.ID)
	if got, _ := store.Get().Job(job.ID); len(got.Tried) != 0 {
		t.Errorf("Retry kept the tried folders: %v", got.Tried)
	}
}

func TestASongOnACompilationIsSearchedByItsOwnArtist(t *testing.T) {
	song := Job{Tracks: []WantedTrack{{Tags: tag.Tags{Title: "Killshot"}, ArtistFolder: "Various Artists", SongArtist: "Sad Night Dynamite"}}}
	if got := searchText(song, false); got != "sad night dynamite killshot" {
		t.Errorf("searched %q", got)
	}
	album := Job{ReleaseGroupID: "rg", Tracks: []WantedTrack{{Tags: tag.Tags{Album: "100 Greatest 2020 Songs"}, ArtistFolder: "Various Artists", SongArtist: "Sad Night Dynamite"}}}
	if got := searchText(album, false); got != "various artists 100 greatest 2020 songs" {
		t.Errorf("an album searched %q", got)
	}
}

func TestLooseTracksDropSpotifysExtras(t *testing.T) {
	for _, c := range []struct {
		lookup                          Lookup
		title, artistFolder, songArtist string
	}{
		{Lookup{Artist: "Mura Masa,slowthai", Title: "Deal Wiv It (with slowthai)"}, "Deal Wiv It", "Mura Masa", "Mura Masa"},
		{Lookup{Artist: "Magic Whatever feat. Lauren Sanderson", Title: "Save This City"}, "Save This City", "Magic Whatever feat. Lauren Sanderson", "Magic Whatever"},
		{Lookup{Artist: "The Coral", Title: "A Sparrow's Song - Remastered 2021"}, "A Sparrow's Song", "The Coral", "The Coral"},
	} {
		got := looseTrack(c.lookup)
		if got.Tags.Title != c.title || got.ArtistFolder != c.artistFolder || got.SongArtist != c.songArtist {
			t.Errorf("%+v: title %q, folder %q, artist %q", c.lookup, got.Tags.Title, got.ArtistFolder, got.SongArtist)
		}
	}
}

func TestASongLikedTwiceIsQueuedOnce(t *testing.T) {
	store, _ := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	s := &Slurper{Store: store, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }}
	single := spotify.Track{Artist: "YINYO", Title: "Hard Hitter", URI: "spotify:track:single", LikedAt: now.Add(-time.Hour)}
	album := spotify.Track{Artist: "YINYO", Title: "Hard Hitter - Album Version", URI: "spotify:track:album", LikedAt: now}
	if added, _ := s.queueLikedSongs([]spotify.Track{single, album}); added != 1 {
		t.Errorf("queued %d", added)
	}
	_ = store.Update(func(st State) State { st.Jobs = nil; return st })
	other := spotify.Track{Artist: "YINYO", Title: "Hard Hitter (feat. Someone)", URI: "spotify:track:feature"}
	if added, _ := s.queueLikedSongs([]spotify.Track{other}); added != 0 {
		t.Error("the same song by another link was queued after the first was cleared")
	}
}

func TestARetriedLooseSongIsLookedUpAgain(t *testing.T) {
	loose := Job{Lookup: &Lookup{Artist: "Gorillaz", Title: "Aries (feat. Peter Hook and Georgia)"}, Stage: StageFailed}
	loose.Tracks = []WantedTrack{looseTrack(*loose.Lookup)}
	retried := loose.sentBackToStart(time.Now())
	if retried.Stage != StageFinding || len(retried.Tracks) != 0 {
		t.Errorf("stage %s, tracks %d", retried.Stage, len(retried.Tracks))
	}
	album := Job{ReleaseGroupID: "rg", Tracks: []WantedTrack{{Path: "/music/1.flac"}, {}}}
	if retried := album.sentBackToStart(time.Now()); retried.Stage != StageSearching || len(retried.Tracks) != 2 {
		t.Errorf("an album lost its tracks: %s, %d", retried.Stage, len(retried.Tracks))
	}
}

// On 2026-12-02 a liked song Spotify had taken down, with no title or artist, sent slskd an empty search every tick,
// which it refused, and held every newer rating.
func TestASongWithNoNamesFailsRatherThanSearchingNothing(t *testing.T) {
	store, _ := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	s := &Slurper{Store: store, Log: slog.New(slog.DiscardHandler), Now: time.Now}
	job := newJob(FromLikedSongs, time.Now())
	job.Stage, job.Lookup = StageSearching, &Lookup{}
	job.Tracks = []WantedTrack{looseTrack(*job.Lookup)}
	if got := s.search(t.Context(), job); got.Stage != StageFailed {
		t.Errorf("stage %s, note %q", got.Stage, got.Note)
	}
	if added, _ := s.queueLikedSongs([]spotify.Track{{URI: "spotify:track:gone"}}); added != 0 {
		t.Error("queued a liked song with no title")
	}
}

func TestSoulseekFilesThatArentTheSongSaySo(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v0/searches", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"id": "s-1"}`) })
	mux.HandleFunc("GET /api/v0/searches/s-1", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"isComplete": true}`) })
	mux.HandleFunc("GET /api/v0/searches/s-1/responses", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]slskd.Response{{Username: "peer", Files: []slskd.File{{Filename: `music\Vince Staples\BAGNAK.m4a`, Size: 1}}}})
	})
	mux.HandleFunc("DELETE /api/v0/searches/s-1", func(http.ResponseWriter, *http.Request) {})
	soulseek := httptest.NewServer(mux)
	defer soulseek.Close()
	store, _ := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	s := &Slurper{Store: store, Slskd: slskd.New(soulseek.URL, "key", nil), Log: slog.New(slog.DiscardHandler), Now: time.Now}
	job := newJob(FromLikedSongs, time.Now())
	job.Stage = StageSearching
	job.Tracks = []WantedTrack{{Tags: tag.Tags{Title: "BAGNAK"}, SongArtist: "Vince Staples"}}
	_ = store.Update(func(st State) State { return st.WithJob(job) })
	s.step(t.Context(), job)
	got, _ := store.Get().Job(job.ID)
	if got.Note != "Soulseek had 1 file, none of them the song in FLAC or MP3" || got.NextSearch().IsZero() {
		t.Errorf("note %q, next search %v", got.Note, got.NextSearch())
	}
}

func TestStateUpdatesNeverChangeOldCopies(t *testing.T) {
	before := State{Jobs: []Job{{ID: "a", Stage: StageFinding}}}
	after := before.WithJob(Job{ID: "a", Stage: StageDone})
	if before.Jobs[0].Stage != StageFinding || after.Jobs[0].Stage != StageDone {
		t.Errorf("before %s, after %s", before.Jobs[0].Stage, after.Jobs[0].Stage)
	}
}

func TestRetryFailedSendsBackOnlyFailedJobs(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	_ = store.Update(func(st State) State {
		st = st.WithJob(Job{ID: "failed-1", Stage: StageFailed, Searches: 3, Note: "Nothing on Soulseek"})
		st = st.WithJob(Job{ID: "failed-2", Stage: StageFailed})
		return st.WithJob(Job{ID: "done", Stage: StageDone})
	})
	s := &Slurper{Store: store, Now: time.Now}
	if err := s.RetryFailed(); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]Stage{"failed-1": StageFinding, "failed-2": StageFinding, "done": StageDone} {
		job, _ := store.Get().Job(id)
		if job.Stage != want {
			t.Errorf("%s: %s, want %s", id, job.Stage, want)
		}
	}
	retried, _ := store.Get().Job("failed-1")
	if retried.Searches != 0 || retried.Note != "" {
		t.Errorf("failed-1 kept %d searches and note %q", retried.Searches, retried.Note)
	}
}

func TestALikeOnNoReleaseIsSearchedBySpotifysNames(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ws/2/recording/rec-cry", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"id": "rec-cry", "releases": []}`)
	})
	mb := httptest.NewServer(mux)
	defer mb.Close()
	store, _ := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	s := &Slurper{Store: store, Library: library.New(t.TempDir()), MusicBrainz: musicbrainz.New(mb.URL, nil), Log: slog.New(slog.DiscardHandler), Now: time.Now}
	job := newJob(FromLikedSongs, time.Now())
	job.RecordingID, job.Lookup = "rec-cry", &Lookup{Artist: "Confetti", Title: "Cry"}
	got := s.find(t.Context(), job)
	if got.Stage != StageSearching || len(got.Tracks) != 1 || got.Tracks[0].Tags.Title != "Cry" {
		t.Errorf("stage %s, note %q, tracks %v", got.Stage, got.Note, got.Tracks)
	}
}

func TestSearchTextDropsFeatures(t *testing.T) {
	job := Job{Tracks: []WantedTrack{{ArtistFolder: "Yung Kayo", Tags: tag.Tags{Title: "YEET (feat. Yeat)"}}}}
	if got := searchText(job, false); got != "yung kayo yeet" {
		t.Errorf("searchText = %q", got)
	}
}

func TestSearchTextSplitsAtApostrophes(t *testing.T) {
	job := Job{Tracks: []WantedTrack{{ArtistFolder: "Boon", Tags: tag.Tags{Title: "Don’t Worry"}}}}
	if got := searchText(job, false); got != "boon don t worry" {
		t.Errorf("searchText = %q", got)
	}
}

// On 2026-12-02, 65 liked songs by small artists waited on a pick between other artists' songs of the same name: the
// wildcarded artist found few of their files, and a plain search found them.
func TestASearchWildcardsTheArtistOnlyWhenPlainFindsNothing(t *testing.T) {
	var searched []string
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v0/searches", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ SearchText string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		searched = append(searched, body.SearchText)
		_, _ = io.WriteString(w, `{"id": "s-1"}`)
	})
	mux.HandleFunc("GET /api/v0/searches/s-1", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"isComplete": true}`) })
	mux.HandleFunc("GET /api/v0/searches/s-1/responses", func(w http.ResponseWriter, _ *http.Request) {
		isPlain := len(searched) == 1
		if isPlain {
			_, _ = io.WriteString(w, `[]`)
			return
		}
		_ = json.NewEncoder(w).Encode([]slskd.Response{{Username: "peer", Files: []slskd.File{{Filename: `music\Franz Ferdinand\Take Me Out.m4a`, Size: 1}}}})
	})
	mux.HandleFunc("DELETE /api/v0/searches/s-1", func(http.ResponseWriter, *http.Request) {})
	soulseek := httptest.NewServer(mux)
	defer soulseek.Close()
	store, _ := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	s := &Slurper{Store: store, Slskd: slskd.New(soulseek.URL, "key", nil), Log: slog.New(slog.DiscardHandler), Now: time.Now}
	job := newJob(FromLikedSongs, time.Now())
	job.Stage = StageSearching
	job.Tracks = []WantedTrack{{Tags: tag.Tags{Title: "Take Me Out"}, SongArtist: "Franz Ferdinand"}}
	_ = store.Update(func(st State) State { return st.WithJob(job) })
	s.step(t.Context(), job)
	want := []string{"franz ferdinand take me out", "*ranz *erdinand take me out"}
	if !slices.Equal(searched, want) {
		t.Errorf("searched %q, want %q", searched, want)
	}
}

func TestSearchTextWildcardsTheArtistPastExcludedPhrases(t *testing.T) {
	cases := map[string]string{
		"Franz Ferdinand": "*ranz *erdinand take me out",
		"Beyoncé":         "*eyonce take me out",
		"DJ Shadow":       "dj *hadow take me out",
	}
	for artist, want := range cases {
		job := Job{Tracks: []WantedTrack{{ArtistFolder: artist, Tags: tag.Tags{Title: "Take Me Out"}}}}
		if got := searchText(job, true); got != want {
			t.Errorf("searchText for %s = %q, want %q", artist, got, want)
		}
	}
}

func TestOwnPlaylistsSyncAgainWhenChanged(t *testing.T) {
	modified := "2026-11-30T10:00:00+00:00"
	tracks := []string{"rec-1"}
	var sawToken bool
	lb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawToken = sawToken || r.Header.Get("Authorization") == "Token secret"
		switch r.URL.Path {
		case "/1/user/antboy/playlists/createdfor":
			_, _ = io.WriteString(w, `{"playlists": []}`)
		case "/1/user/antboy/playlists":
			_, _ = io.WriteString(w, `{"playlists": [{"playlist": {"identifier": "https://listenbrainz.org/playlist/pl-1", "title": "gym",
				"extension": {"https://musicbrainz.org/doc/jspf#playlist": {"last_modified_at": "`+modified+`", "public": false}}}}]}`)
		case "/1/playlist/pl-1":
			var items []map[string]any
			for _, id := range tracks {
				items = append(items, map[string]any{"identifier": []string{"https://musicbrainz.org/recording/" + id}, "title": id})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"playlist": map[string]any{"track": items}})
		}
	}))
	defer lb.Close()
	store, _ := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	s := &Slurper{
		Store: store, Library: library.New(t.TempDir()), Log: slog.New(slog.DiscardHandler),
		ListenBrainz: listenbrainz.New(lb.URL, nil).WithToken("secret"),
		Config:       Config{ListenBrainzUser: "antboy"},
		Now:          func() time.Time { return now },
	}
	sync := func() int {
		now = now.Add(2 * time.Hour)
		s.syncPlaylists(t.Context())
		return len(store.Get().Jobs)
	}
	if got := sync(); got != 1 {
		t.Fatalf("first sync queued %d", got)
	}
	if got := sync(); got != 1 {
		t.Errorf("an unchanged playlist queued again: %d jobs", got)
	}
	modified, tracks = "2026-11-30T15:00:00+00:00", []string{"rec-1", "rec-2"}
	if got := sync(); got != 2 {
		t.Errorf("after a change, %d jobs, want the new song too", got)
	}
	if job := store.Get().Jobs[0]; job.From != "gym" || job.ShouldRate {
		t.Errorf("job from %q, rated %v", job.From, job.ShouldRate)
	}
	if !sawToken {
		t.Error("the token wasn't sent")
	}
}

func TestPlaylistsAreMirroredInPlexAsTheirSongsArrive(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	libraryDir := t.TempDir()
	file := func(rec, title string) {
		path := filepath.Join(libraryDir, "Gorillaz", title+".flac")
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		out, err := exec.CommandContext(t.Context(), "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "anullsrc", "-t", "1",
			"-metadata", "title="+title, "-metadata", "MUSICBRAINZ_TRACKID="+rec, path).CombinedOutput()
		if err != nil {
			t.Fatalf("ffmpeg: %v: %s", err, out)
		}
	}
	file("rec-1", "Aries")

	lb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/1/user/antboy/playlists/createdfor":
			_, _ = io.WriteString(w, `{"playlists": [
				{"playlist": {"identifier": "https://listenbrainz.org/playlist/new", "title": "Weekly Jams, this week",
					"extension": {"https://musicbrainz.org/doc/jspf#playlist": {"additional_metadata": {"algorithm_metadata": {"source_patch": "weekly-jams"}}}}}},
				{"playlist": {"identifier": "https://listenbrainz.org/playlist/old", "title": "Weekly Jams, last week",
					"extension": {"https://musicbrainz.org/doc/jspf#playlist": {"additional_metadata": {"algorithm_metadata": {"source_patch": "weekly-jams"}}}}}}]}`)
		case "/1/user/antboy/playlists":
			_, _ = io.WriteString(w, `{"playlists": []}`)
		case "/1/playlist/new":
			_, _ = io.WriteString(w, `{"playlist": {"track": [
				{"identifier": ["https://musicbrainz.org/recording/rec-2"], "title": "Tranz"},
				{"identifier": ["https://musicbrainz.org/recording/rec-1"], "title": "Aries"}]}}`)
		case "/1/playlist/old":
			_, _ = io.WriteString(w, `{"playlist": {"track": [{"identifier": ["https://musicbrainz.org/recording/rec-9"], "title": "Old"}]}}`)
		}
	}))
	defer lb.Close()

	var created, filled []string
	isMade := false
	plex := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.URL.Path == "/identity":
			_, _ = io.WriteString(w, `{"MediaContainer": {"machineIdentifier": "box"}}`)
		case r.URL.Path == "/playlists" && r.Method == http.MethodGet:
			if isMade {
				_, _ = io.WriteString(w, `{"MediaContainer": {"Metadata": [{"ratingKey": "77", "title": "Weekly Jams", "smart": false}]}}`)
				return
			}
			_, _ = io.WriteString(w, `{"MediaContainer": {}}`)
		case r.URL.Path == "/playlists" && r.Method == http.MethodPost:
			isMade = true
			created = append(created, q.Get("title")+" "+q.Get("uri"))
		case r.URL.Path == "/playlists/77/items" && r.Method == http.MethodPut:
			filled = append(filled, q.Get("uri"))
		case r.URL.Path == "/library/sections/1/all":
			file := "/plex/music/Gorillaz/" + q.Get("title") + ".flac"
			_, _ = fmt.Fprintf(w, `{"MediaContainer": {"Metadata": [{"ratingKey": "key-%s", "Media": [{"Part": [{"file": %q}]}]}]}}`, q.Get("title"), file)
		}
	}))
	defer plex.Close()

	lib := library.New(libraryDir)
	store, _ := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	s := &Slurper{
		Store: store, Library: lib, Log: slog.New(slog.DiscardHandler),
		ListenBrainz: listenbrainz.New(lb.URL, nil),
		Plex:         plexclient.New(plex.URL, "token", "1", plex.Client()),
		Config:       Config{ListenBrainzUser: "antboy", PlexLibraryRoot: "/plex/music"},
		Now:          func() time.Time { return now },
	}
	sync := func() {
		s.untagged, _ = lib.Index()
		s.indexed = true
		now = now.Add(2 * time.Hour)
		s.syncPlaylists(t.Context())
	}

	sync()
	wantFirst := []string{"Weekly Jams server://box/com.plexapp.plugins.library/library/metadata/key-Aries"}
	if !reflect.DeepEqual(created, wantFirst) {
		t.Fatalf("created %v, want this week's Weekly Jams with the song in the library", created)
	}
	sync()
	if len(filled) != 0 {
		t.Errorf("rewrote an unchanged playlist: %v", filled)
	}
	file("rec-2", "Tranz")
	sync()
	wantFilled := []string{"server://box/com.plexapp.plugins.library/library/metadata/key-Tranz,key-Aries"}
	if !reflect.DeepEqual(filled, wantFilled) {
		t.Errorf("filled %v, want both songs in the playlist's order", filled)
	}
}

func TestLikedSongsAreNotQueuedAgainOnceCleared(t *testing.T) {
	liked := []string{"spotify:track:1"}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/token":
			_, _ = io.WriteString(w, `{"access_token": "access"}`)
		case "/v1/me/tracks":
			var items []map[string]any
			for _, uri := range liked {
				items = append(items, map[string]any{"track": map[string]any{"name": uri, "uri": uri,
					"album": map[string]string{"name": "a"}, "artists": []map[string]string{{"name": "Yeat"}}}})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		}
	}))
	defer api.Close()
	client := spotify.New("app", "shh", "https://slurp.example/spotify/callback", api.Client())
	client.AccountsURL, client.APIURL = api.URL, api.URL
	store, _ := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	_ = store.Update(func(st State) State { st.Spotify.RefreshToken = "refresh"; return st })
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	s := &Slurper{Store: store, Spotify: client, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }}
	sync := func() int {
		now = now.Add(2 * time.Hour)
		s.syncLikedSongs(t.Context())
		return len(store.Get().Jobs)
	}
	if got := sync(); got != 1 {
		t.Fatalf("first sync queued %d", got)
	}
	if job := store.Get().Jobs[0]; job.From != FromLikedSongs || !job.ShouldRate {
		t.Errorf("job from %q, rated %v", job.From, job.ShouldRate)
	}
	_ = store.Update(func(st State) State { st.Jobs = nil; return st })
	liked = []string{"spotify:track:2", "spotify:track:1"}
	if got := sync(); got != 1 {
		t.Errorf("after clearing, %d jobs, want only the newly liked song", got)
	}
	if problem := store.Get().Spotify.Problem; problem != "" {
		t.Errorf("sync problem %q", problem)
	}
}

func TestLikedSongsAreRatedInTheOrderTheyWereLiked(t *testing.T) {
	store, _ := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	s := &Slurper{Store: store, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }, busy: map[string]bool{}}
	liked := func(n int) spotify.Track {
		return spotify.Track{Title: fmt.Sprint(n), URI: fmt.Sprint("spotify:track:", n), LikedAt: now.AddDate(0, 0, -10+n)}
	}
	if _, err := s.queueLikedSongs([]spotify.Track{liked(3), liked(2), liked(1)}); err != nil {
		t.Fatal(err)
	}
	stepOrder := s.jobsToStep()
	for i, want := range []string{"1", "2", "3"} {
		if stepOrder[i].Title != want {
			t.Fatalf("step order %v %v %v, want oldest like first", stepOrder[0].Title, stepOrder[1].Title, stepOrder[2].Title)
		}
	}
	newest := stepOrder[2]
	if older, isWaiting := s.olderLikedSongOnItsWay(newest); !isWaiting || older.Title != "1" && older.Title != "2" {
		t.Errorf("the newest like didn't wait on an older one")
	}
	_ = store.Update(func(st State) State {
		for i := range st.Jobs {
			if st.Jobs[i].Title != "3" {
				st.Jobs[i] = st.Jobs[i].moveTo(StageDone, "", now)
			}
		}
		return st
	})
	if _, isWaiting := s.olderLikedSongOnItsWay(newest); isWaiting {
		t.Error("the newest like still waits once the older ones are done")
	}
}

// TestEachStageHasSlotsOfItsOwn is 2026-12-02's queue: sharing, 596 ratings took the lookups' slots, and put after
// them, 1500 lookups always due left the ratings none.
func TestEachStageHasSlotsOfItsOwn(t *testing.T) {
	pools := newWorkerPools(1)
	for _, stage := range []Stage{StageFinding, StageSearching, StageChoosing, StageDownloading, StageFiling, StageRating, StageDone, StageFailed} {
		hasNoSlots := pools.poolFor(Job{Stage: stage}) == nil
		if stage.IsActive() && hasNoSlots {
			t.Errorf("%s has no slots, so its jobs never step", stage)
		}
	}
	pools.poolFor(Job{Stage: StageFinding}) <- struct{}{}
	select {
	case pools.poolFor(Job{Stage: StageRating}) <- struct{}{}:
	default:
		t.Error("a rating found no slot with the lookups' slots full")
	}
}

// On 2026-12-02 each rating behind an older like rechecked on a 30-minute timer of its own, so a like that checked
// just before the one ahead of it finished sat out another half hour, and 1100 ratings went a few an hour.
func TestARatingBehindAnOlderLikeStepsTheTickAfterItsDone(t *testing.T) {
	store, _ := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	s := &Slurper{Store: store, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }, busy: map[string]bool{}}
	older := newJob(FromLikedSongs, now)
	older.Stage, older.ShouldRate, older.Lookup = StageSearching, true, &Lookup{LikedAt: now.Add(-time.Hour)}
	older.NextTry = now.Add(time.Hour)
	newer := newJob(FromLikedSongs, now)
	newer.Stage, newer.ShouldRate, newer.Lookup = StageRating, true, &Lookup{LikedAt: now}
	_ = store.Update(func(st State) State { return st.WithJob(older).WithJob(newer) })
	newer = s.rate(t.Context(), newer)
	_ = store.UpdateJob(newer.ID, func(Job) Job { return newer })
	if due := s.jobsToStep(); len(due) != 0 {
		t.Fatalf("stepped %d jobs with the older like still on its way", len(due))
	}
	_ = store.UpdateJob(older.ID, func(j Job) Job { return j.moveTo(StageDone, "", now) })
	due := s.jobsToStep()
	if len(due) != 1 || due[0].ID != newer.ID {
		t.Errorf("stepped %v, not the newer like, once the older one was done", due)
	}
}

func TestA161RatingWaitingOnItsTimerStepsOnceTheOlderLikeIsDone(t *testing.T) {
	store, _ := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	s := &Slurper{Store: store, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }, busy: map[string]bool{}}
	job := newJob(FromLikedSongs, now)
	job.Stage, job.ShouldRate, job.Lookup = StageRating, true, &Lookup{LikedAt: now}
	job = job.waitUntil(now.Add(30*time.Minute), "rating after the older like I'm Waiting For The Man")
	_ = store.Update(func(st State) State { return st.WithJob(job) })
	if due := s.jobsToStep(); len(due) != 1 {
		t.Errorf("stepped %d jobs, so a 1.6.1 rating still sat out its timer", len(due))
	}
}

func TestAdoptLooksUpFilesWithoutIDsByName(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	libraryDir := t.TempDir()
	loose := filepath.Join(libraryDir, "Yeat", "Unknown", "ILUV.flac")
	_ = os.MkdirAll(filepath.Dir(loose), 0o755)
	out, err := exec.CommandContext(t.Context(), "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "anullsrc", "-t", "1",
		"-metadata", "title=ILUV (feat. Someone)", "-metadata", "artist=Yeat", loose).CombinedOutput()
	if err != nil {
		t.Fatalf("ffmpeg: %v: %s", err, out)
	}
	store, _ := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	mb := fakeMusicBrainz(t)
	s := &Slurper{Store: store, Library: library.New(libraryDir), MusicBrainz: musicbrainz.New(mb.URL, nil).WithCoverArtBase(mb.URL),
		Log: slog.New(slog.DiscardHandler), Now: time.Now}
	s.adopt(t.Context())

	adopted := filepath.Join(libraryDir, "Yeat", "2093 (2024)", "03 - ILUV.flac")
	ids, err := tag.Read(adopted)
	if err != nil || ids.RecordingID != "rec-1" || ids.ReleaseID != "rel-1" {
		t.Fatalf("adopted file %+v, %v; skipped %v", ids, err, store.Get().Adopt.Skipped)
	}
	if got := store.Get().Adopt; got.Moved != 1 || got.Checked != 1 {
		t.Errorf("adopt %+v", got)
	}
}

// TestAnAdoptCutShortByARestartRunsAgain is 2026-12-02: a deploy stopped the pass at 1593 of 2472 files, and the
// saved running flag kept it "running" with no way to start another.
func TestAnAdoptCutShortByARestartRunsAgain(t *testing.T) {
	store, _ := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	_ = store.Update(func(st State) State {
		st.Adopt = Adopt{IsRunning: true, Total: 2472, Checked: 1593}
		return st
	})
	s := &Slurper{Store: store, Library: library.New(t.TempDir()), Log: slog.New(slog.DiscardHandler), Now: time.Now}
	s.restartAdoptCutShort(t.Context())
	deadline := time.Now().Add(5 * time.Second)
	for store.Get().Adopt.IsRunning && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := store.Get().Adopt; got.IsRunning || got.Finished.IsZero() || got.Checked != 0 {
		t.Errorf("adopt %+v, want a fresh pass over the empty library, finished", got)
	}
}

func TestSongsNotOnSoulseekAreSearchedDailyFor90Days(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v0/searches", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"id": "s-1"}`) })
	mux.HandleFunc("GET /api/v0/searches/s-1", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"isComplete": true}`) })
	mux.HandleFunc("GET /api/v0/searches/s-1/responses", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `[]`) })
	mux.HandleFunc("DELETE /api/v0/searches/s-1", func(http.ResponseWriter, *http.Request) {})
	soulseek := httptest.NewServer(mux)
	defer soulseek.Close()
	store, _ := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	start := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	now := start
	mb := fakeMusicBrainz(t)
	s := &Slurper{Store: store, Library: library.New(t.TempDir()), MusicBrainz: musicbrainz.New(mb.URL, nil),
		Slskd: slskd.New(soulseek.URL, "key", nil), Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }}
	job := newJob(FromLikedSongs, now)
	job.Stage, job.Title, job.RecordingID = StageSearching, "ILUV", "rec-1"
	job.Tracks = []WantedTrack{{Tags: tag.Tags{Title: "ILUV"}, ArtistFolder: "Yeat"}}
	_ = store.Update(func(st State) State { return st.WithJob(job) })
	// stepSearch steps through finding, if it was sent back there, and one search.
	stepSearch := func() Job {
		for range 2 {
			job, _ := store.Get().Job(job.ID)
			s.step(t.Context(), job)
			job, _ = store.Get().Job(job.ID)
			if job.Stage != StageSearching {
				return job
			}
		}
		job, _ := store.Get().Job(job.ID)
		return job
	}
	searchAgainAt := func(at time.Time) Stage {
		now = at
		s.searchAgainWhereDue()
		job, _ := store.Get().Job(job.ID)
		return job.Stage
	}

	if got := stepSearch(); got.Note != noteNothingOnSoulseek || !got.NextSearch().Equal(start.Add(searchAgainEvery)) {
		t.Fatalf("after the first search: %q, next search %v", got.Note, got.NextSearch())
	}
	if stage := searchAgainAt(start.Add(time.Hour)); stage != StageFailed {
		t.Errorf("searched again an hour later: %s", stage)
	}
	if stage := searchAgainAt(start.Add(25 * time.Hour)); stage != StageFinding {
		t.Errorf("not searched again the next day: %s", stage)
	}
	if got := stepSearch(); !got.UnfoundSince.Equal(start) {
		t.Errorf("unfound since %v, want the first search", got.UnfoundSince)
	}
	_ = searchAgainAt(start.Add(91 * 24 * time.Hour))
	if got := stepSearch(); got.Stage != StageFailed || !got.NextSearch().IsZero() {
		t.Errorf("after 91 days: %s %q, next search %v", got.Stage, got.Note, got.NextSearch())
	}
}

func TestSongsUnfoundBeforeTheRetrySearchADayAfterTheyLastChanged(t *testing.T) {
	changed := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	waiting := Job{Stage: StageChoosing, Changed: changed}
	if next := waiting.NextSearch(); !next.Equal(changed.Add(searchAgainEvery)) {
		t.Errorf("a song waiting on a pick searches again at %v", next)
	}
	brokenTag := Job{Stage: StageFailed, Note: "tagging: bad file", Changed: changed}
	if next := brokenTag.NextSearch(); !next.IsZero() {
		t.Errorf("a tagging failure searches again at %v", next)
	}
}

func TestSweepKeepsOnlyFoldersActiveJobsWaitOn(t *testing.T) {
	downloads := t.TempDir()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	store, _ := OpenStore(filepath.Join(t.TempDir(), "state.json"))
	_ = store.Update(func(State) State {
		return State{Jobs: []Job{
			{ID: "done", Stage: StageDone, Download: &Download{Folder: "slurparr/done-0"}},
			{ID: "busy", Stage: StageDownloading, Download: &Download{Folder: "slurparr/busy-1"}},
		}}
	})
	longAgo := now.Add(-time.Hour)
	folders := map[string]time.Time{"done-0": longAgo, "busy-0": longAgo, "busy-1": longAgo, "unknown-0": now}
	for name, changed := range folders {
		dir := filepath.Join(downloads, "slurparr", name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, "song.flac"), []byte("x"), 0o644)
		_ = os.Chtimes(dir, changed, changed)
	}
	s := &Slurper{Store: store, Config: Config{DownloadsDir: downloads}, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }}

	s.sweepDownloads()

	shouldRemain := map[string]bool{"done-0": false, "busy-0": false, "busy-1": true, "unknown-0": true}
	for name, wanted := range shouldRemain {
		_, err := os.Stat(filepath.Join(downloads, "slurparr", name))
		if remains := err == nil; remains != wanted {
			t.Errorf("%s remains %v, want %v", name, remains, wanted)
		}
	}
}

func TestAJobWithItsStagesSlotsFullIsLetGoTillTheNextTick(t *testing.T) {
	s := &Slurper{busy: map[string]bool{}, Log: slog.New(slog.DiscardHandler)}
	pools := newWorkerPools(1)
	pools.poolFor(Job{Stage: StageSearching}) <- struct{}{} // a search holds the only search slot
	s.busy["searching"] = true

	searchStarted := s.startStep(t.Context(), Job{ID: "searching", Stage: StageSearching}, pools)

	s.mu.Lock()
	searchStillBusy := s.busy["searching"]
	s.mu.Unlock()
	if searchStarted || searchStillBusy {
		t.Errorf("a search started (%v) or stayed busy (%v) with its pool full", searchStarted, searchStillBusy)
	}
}
