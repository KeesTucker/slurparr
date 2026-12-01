// Package slurp runs slurparr's jobs: find a song or album on MusicBrainz,
// find it on Soulseek, download it, tag it, file it, and maybe rate it.
package slurp

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"time"

	"github.com/KeesTucker/slurparr/internal/match"
	"github.com/KeesTucker/slurparr/internal/tag"
)

// Stage is where a job is.
type Stage string

const (
	StageFinding     Stage = "finding"     // working out the release and its tracks on MusicBrainz
	StageSearching   Stage = "searching"   // searching Soulseek
	StageChoosing    Stage = "choosing"    // no sure match: waiting for Kees to pick a folder
	StageDownloading Stage = "downloading" // slskd is downloading, then Syncthing copies it over
	StageFiling      Stage = "filing"      // tagging and moving into the library
	StageRating      Stage = "rating"      // waiting for Plex to scan it in, to rate it
	StageDone        Stage = "done"
	StageFailed      Stage = "failed"
)

// IsActive says the job still has work to do on its own.
func (s Stage) IsActive() bool {
	return s != StageChoosing && s != StageDone && s != StageFailed
}

// Where a job came from, shown in the queue.
const (
	FromSearch     = "Search"
	FromLikedSongs = "Liked songs"
)

// Job is one song or album to get.
type Job struct {
	ID    string `json:"id"`
	From  string `json:"from"`
	Stage Stage  `json:"stage"`
	// Note says why it failed or what it's waiting on.
	Note    string    `json:"note,omitempty"`
	Added   time.Time `json:"added"`
	Changed time.Time `json:"changed"`
	// NextTry holds the job back until then: a wait between download checks,
	// or a retry after an error.
	NextTry time.Time `json:"nextTry,omitzero"`
	// ShouldRate gives its songs four stars in Plex. Only liked songs are.
	ShouldRate bool `json:"shouldRate,omitempty"`

	// What was asked for: a recording, a release group (an album), or a
	// name to look up (a Spotify liked song).
	RecordingID    string  `json:"recordingId,omitempty"`
	ReleaseGroupID string  `json:"releaseGroupId,omitempty"`
	Lookup         *Lookup `json:"lookup,omitempty"`
	Title          string  `json:"title"`
	Artist         string  `json:"artist"`

	// Tracks are filled in by StageFinding.
	Tracks []WantedTrack `json:"tracks,omitempty"`

	Candidates []match.Candidate `json:"candidates,omitempty"`
	// Tried are the folders that failed, by match.Candidate.Key.
	Tried    []string  `json:"tried,omitempty"`
	Download *Download `json:"download,omitempty"`
	Searches int       `json:"searches,omitempty"`
	// UnfoundSince is when Soulseek first had no sure folder for it. SearchAgainAt is when the daily retry searches
	// again, zero once it's found or given up on.
	UnfoundSince  time.Time `json:"unfoundSince,omitzero"`
	SearchAgainAt time.Time `json:"searchAgainAt,omitzero"`
}

const (
	searchAgainEvery = 24 * time.Hour
	// searchAgainFor is how long the daily retry keeps looking. Some songs, like covers made for streaming, never
	// reach Soulseek.
	searchAgainFor = 90 * 24 * time.Hour
	// noteNothingOnSoulseek and noteSoulseekHad start the failures the daily retry picks up: no files at all, or
	// files that weren't the song.
	noteNothingOnSoulseek = "nothing on Soulseek"
	noteSoulseekHad       = "Soulseek had"
)

// NextSearch is when the daily retry searches for the job again, zero for never. Jobs unfound before the retry
// existed have no times yet, so they count from when they last changed.
func (j Job) NextSearch() time.Time {
	isNotOnSoulseek := j.Note == noteNothingOnSoulseek || strings.HasPrefix(j.Note, noteSoulseekHad)
	isUnfound := j.Stage == StageChoosing || j.Stage == StageFailed && isNotOnSoulseek
	switch {
	case !isUnfound:
		return time.Time{}
	case j.UnfoundSince.IsZero():
		return j.Changed.Add(searchAgainEvery)
	}
	return j.SearchAgainAt
}

// unfound is j to search again tomorrow, or never once it has been looking for searchAgainFor.
func (j Job) unfound(now time.Time) Job {
	if j.UnfoundSince.IsZero() {
		j.UnfoundSince = now
	}
	j.SearchAgainAt = now.Add(searchAgainEvery)
	hasLookedLongEnough := now.Sub(j.UnfoundSince) >= searchAgainFor
	if hasLookedLongEnough {
		j.SearchAgainAt = time.Time{}
	}
	return j
}

// found is j with the daily retry's times cleared.
func (j Job) found() Job {
	j.UnfoundSince, j.SearchAgainAt = time.Time{}, time.Time{}
	return j
}

// IsAlbum says the job is a whole release group.
func (j Job) IsAlbum() bool { return j.ReleaseGroupID != "" }

// Lookup is a song as Spotify names it.
type Lookup struct {
	Artist     string `json:"artist"`
	Title      string `json:"title"`
	Album      string `json:"album"`
	SpotifyURI string `json:"spotifyUri"`
	// LikedAt is when it was liked, which sets the order liked songs are rated in. Zero on songs from the export.
	LikedAt time.Time `json:"likedAt,omitzero"`
}

// WantedTrack is one song to download, with the tags it will get.
type WantedTrack struct {
	Tags tag.Tags `json:"tags"`
	// ArtistFolder is the artist folder it's filed in: the release's main
	// artist, without the features.
	ArtistFolder string `json:"artistFolder"`
	// SongArtist is the song's own main artist, which a song is searched and matched by. On a compilation the
	// folder is Various Artists, and searching that finds other songs with the name.
	SongArtist    string `json:"songArtist,omitempty"`
	LengthSeconds int    `json:"lengthSeconds"`
	// Path is where it is in the library, once it's there.
	Path    string `json:"path,omitempty"`
	IsRated bool   `json:"isRated,omitempty"`
}

// artistToSearchFor is who a song is searched and matched by. Tracks found before SongArtist existed have only
// their folder.
func (t WantedTrack) artistToSearchFor() string {
	if t.SongArtist != "" {
		return t.SongArtist
	}
	return t.ArtistFolder
}

// Download is the folder being downloaded.
type Download struct {
	Candidate match.Candidate `json:"candidate"`
	// Folder is where slskd saves it, relative to its downloads folder.
	Folder         string    `json:"folder"`
	Started        time.Time `json:"started"`
	LastProgress   time.Time `json:"lastProgress"`
	Bytes          int64     `json:"bytes"`
	TotalBytes     int64     `json:"totalBytes"`
	TransfersEnded time.Time `json:"transfersEnded,omitzero"`
}

// Progress is how far the download is, from 0 to 1.
func (d Download) Progress() float64 {
	if d.TotalBytes == 0 {
		return 0
	}
	return float64(d.Bytes) / float64(d.TotalBytes)
}

// moveTo is j at a new stage, with a note (empty clears it).
func (j Job) moveTo(stage Stage, note string, now time.Time) Job {
	j.Stage, j.Note, j.Changed, j.NextTry = stage, note, now, time.Time{}
	return j
}

// waitUntil is j held back until then, with a note on why.
func (j Job) waitUntil(then time.Time, note string) Job {
	j.NextTry, j.Note = then, note
	return j
}

func newJob(from string, now time.Time) Job {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return Job{ID: hex.EncodeToString(b), From: from, Stage: StageFinding, Added: now, Changed: now}
}
