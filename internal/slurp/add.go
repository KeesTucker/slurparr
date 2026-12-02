package slurp

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/KeesTucker/slurparr/internal/musicbrainz"
	"github.com/KeesTucker/slurparr/internal/spotify"
	"github.com/KeesTucker/slurparr/internal/tag"
)

// AddSong queues a recording. A recording already queued and not failed
// isn't queued twice.
func (s *Slurper) AddSong(recordingID, title, artist, from string, shouldRate bool) (Job, error) {
	job := newJob(from, s.Now())
	job.RecordingID, job.Title, job.Artist, job.ShouldRate = recordingID, title, artist, shouldRate
	return s.addUnlessQueued(job, func(j Job) bool { return j.RecordingID == recordingID && !j.IsAlbum() })
}

// AddAlbum queues a whole release group.
func (s *Slurper) AddAlbum(releaseGroupID, title, artist string) (Job, error) {
	job := newJob(FromSearch, s.Now())
	job.ReleaseGroupID, job.Title, job.Artist = releaseGroupID, title, artist
	return s.addUnlessQueued(job, func(j Job) bool { return j.ReleaseGroupID == releaseGroupID })
}

// queueLikedSongs queues every liked song not queued before, oldest like
// first, to be rated four stars, and marks them seen. It returns how many
// were new.
func (s *Slurper) queueLikedSongs(tracks []spotify.Track) (int, error) {
	oldestFirst := slices.Clone(tracks)
	slices.SortStableFunc(oldestFirst, func(a, b spotify.Track) int { return a.LikedAt.Compare(b.LikedAt) })
	added := 0
	known := s.knownLikedSongs()
	knownSongs := s.knownLikedSongKeys()
	now := s.Now()
	err := s.Store.Update(func(st State) State {
		uris := make([]string, 0, len(oldestFirst))
		songs := make([]string, 0, len(oldestFirst))
		for _, t := range oldestFirst {
			song := likedSongKey(t.Artist, t.Title)
			uris, songs = append(uris, t.URI), append(songs, song)
			// Spotify lists a song it has taken down with no title or artist: there's nothing to search for.
			isTakenDown := strings.TrimSpace(t.Title) == ""
			if known[t.URI] || knownSongs[song] || isTakenDown {
				continue
			}
			known[t.URI], knownSongs[song] = true, true
			// The jobs step in the order they were added, so each is a moment after the like before it.
			job := newJob(FromLikedSongs, now.Add(time.Duration(added)*time.Millisecond))
			job.Lookup = &Lookup{Artist: t.Artist, Title: t.Title, Album: t.Album, SpotifyURI: t.URI, LikedAt: t.LikedAt}
			job.Title, job.Artist, job.ShouldRate = t.Title, t.Artist, true
			st = st.WithJob(job)
			added++
		}
		st.Spotify = st.Spotify.withSeen(uris, songs)
		return st
	})
	return added, err
}

var errAlreadyQueued = errors.New("already queued")

func (s *Slurper) addUnlessQueued(job Job, isSame func(Job) bool) (Job, error) {
	var existing Job
	err := s.Store.Update(func(st State) State {
		for _, j := range st.Jobs {
			if isSame(j) && j.Stage != StageFailed {
				existing = j
				return st
			}
		}
		return st.WithJob(job)
	})
	if err != nil {
		return Job{}, err
	}
	if existing.ID != "" {
		return existing, errAlreadyQueued
	}
	return job, nil
}

// IsAlreadyQueued says Add found the same thing already in the queue.
func IsAlreadyQueued(err error) bool { return errors.Is(err, errAlreadyQueued) }

// Retry sends a job back to the start with every folder open to it again, since a peer that was offline or stalled
// once may not be now. Save This City's only FLAC sat in its tried list, so it failed with the file on offer.
func (s *Slurper) Retry(jobID string) error {
	now := s.Now()
	return s.Store.UpdateJob(jobID, func(j Job) Job { return j.withTriedFoldersForgotten().sentBackToStart(now) })
}

// withTriedFoldersForgotten is j with its tried folders open to it again.
func (j Job) withTriedFoldersForgotten() Job {
	j.Tried = nil
	return j
}

// RetryFailed sends every failed job back to the start in one go, as Retry does.
func (s *Slurper) RetryFailed() error {
	now := s.Now()
	return s.Store.Update(func(st State) State {
		jobs := make([]Job, len(st.Jobs))
		for i, j := range st.Jobs {
			isFailed := j.Stage == StageFailed
			if isFailed {
				j = j.withTriedFoldersForgotten().sentBackToStart(now)
			}
			jobs[i] = j
		}
		st.Jobs = jobs
		return st
	})
}

// sentBackToStart is the job searching again for the tracks it still lacks, or finding its tracks again if it has
// none.
//
// A song with nothing filed is looked up again from scratch, so a retry picks up fixes to how songs are found on
// MusicBrainz and which release they're filed under. An album keeps the tracks it has.
func (j Job) sentBackToStart(now time.Time) Job {
	j.Searches, j.Candidates, j.Download = 0, nil, nil
	isSongWithNothingFiled := !j.IsAlbum() && len(j.missingTracks()) == len(j.Tracks)
	if isSongWithNothingFiled {
		j.Tracks = nil
		return j.moveTo(StageFinding, "", now)
	}
	hasTracks := len(j.missingTracks()) > 0
	if hasTracks {
		return j.moveTo(StageSearching, "", now)
	}
	j.Tracks = nil
	return j.moveTo(StageFinding, "", now)
}

// Remove drops a job from the queue. A running download carries on in slskd.
func (s *Slurper) Remove(jobID string) error {
	return s.Store.Update(func(st State) State { return st.WithoutJob(jobID) })
}

// ClearFinished drops every done job.
func (s *Slurper) ClearFinished() error {
	return s.Store.Update(func(st State) State {
		var kept []Job
		for _, j := range st.Jobs {
			if j.Stage != StageDone {
				kept = append(kept, j)
			}
		}
		st.Jobs = kept
		return st
	})
}

// wantedTrack is a release's track with the tags it'll be written with.
func wantedTrack(r musicbrainz.Release, m musicbrainz.Medium, t musicbrainz.Track) WantedTrack {
	credits := t.Credits
	if len(credits) == 0 {
		credits = r.Credits
	}
	date := r.Date
	if date == "" {
		date = r.ReleaseGroup.FirstRelease
	}
	artistFolder := credits.String()
	if len(r.Credits) > 0 {
		artistFolder = r.Credits[0].Artist.Name
	}
	songArtist := artistFolder
	if len(credits) > 0 {
		songArtist = cmp.Or(credits[0].Name, credits[0].Artist.Name)
	}
	return WantedTrack{
		Tags: tag.Tags{
			Title: t.Title, Artist: credits.String(), Artists: credits.Names(),
			Album: r.Title, AlbumArtist: r.Credits.String(),
			TrackNumber: t.Position, TrackTotal: m.TrackCount, DiscNumber: m.Position, DiscTotal: len(r.Media),
			Date: date, RecordingID: t.Recording.ID, ReleaseTrackID: t.ID, ReleaseID: r.ID,
			ReleaseGroupID: r.ReleaseGroup.ID, ArtistIDs: credits.IDs(), AlbumArtistIDs: r.Credits.IDs(),
		},
		ArtistFolder:  artistFolder,
		SongArtist:    songArtist,
		LengthSeconds: (t.LengthMs + 500) / 1000,
	}
}

// looseTrack is a song MusicBrainz doesn't know, tagged with Spotify's names.
// Spotify joins several artists with commas; the first is the main one.
// The title drops Spotify's features and edition notes, which uploaders rarely put in file names; the search and the
// match use the artist before any "feat." or "&" Spotify joined on.
func looseTrack(l Lookup) WantedTrack {
	firstListed, _, _ := strings.Cut(l.Artist, ",")
	firstListed = strings.TrimSpace(firstListed)
	return WantedTrack{
		Tags:         tag.Tags{Title: spotify.PlainTitle(l.Title), Artist: strings.ReplaceAll(l.Artist, ",", ", "), Album: l.Album, AlbumArtist: firstListed},
		ArtistFolder: firstListed,
		SongArtist:   spotify.MainArtist(l.Artist),
	}
}
