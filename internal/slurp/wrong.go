package slurp

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/KeesTucker/slurparr/internal/library"
)

// FromWrongSong is where a song deleted as the wrong one comes from when no job filed it.
const FromWrongSong = "Wrong song"

// WrongSong deletes a library file that turned out to be another song and gets it again. When a job filed it, that
// job searches again with the file's folder marked tried; otherwise a new job looks it up by its tags.
func (s *Slurper) WrongSong(ctx context.Context, path string) error {
	song, isInLibrary := s.Library.Song(path)
	if !isInLibrary {
		return errors.New("that file isn't in the library")
	}
	if err := s.DeleteSong(ctx, path); err != nil {
		return err
	}
	now := s.Now()
	isOwnedByAJob := false
	err := s.Store.Update(func(st State) State {
		jobs := make([]Job, len(st.Jobs))
		for i, j := range st.Jobs {
			if j.hasTrackAt(path) {
				j = j.withWrongTrackAt(path).sentBackToStart(now)
				j.Note = "the file was the wrong song: searching again"
				isOwnedByAJob = true
			}
			jobs[i] = j
		}
		st.Jobs = jobs
		return st
	})
	if err != nil || isOwnedByAJob {
		return err
	}
	return s.queueAgain(song)
}

// DeleteSong deletes a library file for good and has Plex scan its folder so the song leaves Plexamp too.
func (s *Slurper) DeleteSong(ctx context.Context, path string) error {
	if _, isInLibrary := s.Library.Song(path); !isInLibrary {
		return errors.New("that file isn't in the library")
	}
	if err := s.Library.Delete(path); err != nil {
		return err
	}
	if s.Plex != nil {
		if err := s.Plex.Scan(ctx, s.plexPath(filepath.Dir(path))); err != nil {
			s.Log.Warn("asking Plex to scan", "folder", filepath.Dir(path), "err", err)
		}
	}
	return nil
}

// queueAgain queues a deleted song no job filed, by its recording if it has one, else by its title and artist.
func (s *Slurper) queueAgain(song library.Song) error {
	if song.Title == "" {
		return errors.New("deleted, but it had no title to search for again")
	}
	if song.RecordingID != "" {
		_, err := s.AddSong(song.RecordingID, song.Title, song.Artist, FromWrongSong, false)
		if errors.Is(err, errAlreadyQueued) {
			return nil
		}
		return err
	}
	job := newJob(FromWrongSong, s.Now())
	job.Lookup = &Lookup{Artist: song.Artist, Title: song.Title}
	job.Title, job.Artist = song.Title, song.Artist
	return s.Store.Update(func(st State) State { return st.WithJob(job) })
}

func (j Job) hasTrackAt(path string) bool {
	for _, t := range j.Tracks {
		if t.Path == path {
			return true
		}
	}
	return false
}

// withWrongTrackAt is j missing the track at path again, with the folder it came from marked tried.
func (j Job) withWrongTrackAt(path string) Job {
	tracks := append([]WantedTrack(nil), j.Tracks...)
	for i := range tracks {
		if tracks[i].Path == path {
			tracks[i].Path, tracks[i].IsRated = "", false
		}
	}
	j.Tracks = tracks
	if j.Download != nil {
		j.Tried = append(append([]string(nil), j.Tried...), j.Download.Candidate.Key())
	}
	return j
}

// RetryWaiting sends every job waiting on a folder pick back to the start, as Retry does.
func (s *Slurper) RetryWaiting() error {
	now := s.Now()
	return s.Store.Update(func(st State) State {
		jobs := make([]Job, len(st.Jobs))
		for i, j := range st.Jobs {
			isWaiting := j.Stage == StageChoosing
			if isWaiting {
				j = j.withTriedFoldersForgotten().sentBackToStart(now)
			}
			jobs[i] = j
		}
		st.Jobs = jobs
		return st
	})
}
