package slurp

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// State is everything slurparr remembers. It's never changed in place: Store
// hands out copies and takes back new ones.
type State struct {
	Jobs []Job `json:"jobs"`
	// PlaylistsDone are the ListenBrainz playlists turned into jobs, with the
	// playlist's last change at the time: a later change queues it again.
	PlaylistsDone map[string]time.Time `json:"playlistsDone"`
	PlaylistsAt   time.Time            `json:"playlistsAt"`
	Adopt         Adopt                `json:"adopt"`
	Spotify       SpotifyLink          `json:"spotify"`
}

// SpotifyLink is the Spotify account whose liked songs are downloaded.
type SpotifyLink struct {
	// RefreshToken is what each sync reads the liked songs with, "" till the
	// account is linked.
	RefreshToken string `json:"refreshToken,omitempty"`
	// Seen are the liked songs ever queued, by Spotify URI, so clearing done
	// jobs doesn't queue them again.
	Seen     map[string]bool `json:"seen,omitempty"`
	SyncedAt time.Time       `json:"syncedAt"`
	// Problem is why the last sync failed, "" when it didn't.
	Problem string `json:"problem,omitempty"`
}

// IsLinked says a Spotify account is linked.
func (l SpotifyLink) IsLinked() bool { return l.RefreshToken != "" }

// withSeen is l with uris marked as queued.
func (l SpotifyLink) withSeen(uris []string) SpotifyLink {
	seen := make(map[string]bool, len(l.Seen)+len(uris))
	for uri := range l.Seen {
		seen[uri] = true
	}
	for _, uri := range uris {
		seen[uri] = true
	}
	l.Seen = seen
	return l
}

// Job looks up the job with id.
func (s State) Job(id string) (Job, bool) {
	for _, j := range s.Jobs {
		if j.ID == id {
			return j, true
		}
	}
	return Job{}, false
}

// WithJob is s with job replacing the one with its ID, or added if new.
func (s State) WithJob(job Job) State {
	jobs := slices.Clone(s.Jobs)
	for i, j := range jobs {
		if j.ID == job.ID {
			jobs[i] = job
			s.Jobs = jobs
			return s
		}
	}
	s.Jobs = append(jobs, job)
	return s
}

// WithoutJob is s without the job with id.
func (s State) WithoutJob(id string) State {
	s.Jobs = slices.DeleteFunc(slices.Clone(s.Jobs), func(j Job) bool { return j.ID == id })
	return s
}

// WithPlaylistDone is s with a playlist marked as turned into jobs.
func (s State) WithPlaylistDone(id string, at time.Time) State {
	done := make(map[string]time.Time, len(s.PlaylistsDone)+1)
	for k, v := range s.PlaylistsDone {
		done[k] = v
	}
	done[id] = at
	s.PlaylistsDone = done
	return s
}

// Store holds the state and saves every new version to a JSON file.
type Store struct {
	path string

	mu    sync.Mutex
	state State
}

// OpenStore reads the state at path; a missing file is a fresh start.
func OpenStore(path string) (*Store, error) {
	s := &Store{path: path}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	return s, json.Unmarshal(data, &s.state)
}

// Get returns the current state. Don't change its slices or maps.
func (s *Store) Get() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// Update replaces the state with change's version of it and saves it.
func (s *Store) Update(change func(State) State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := change(s.state)
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.path); err != nil {
		return err
	}
	s.state = next
	return nil
}

// UpdateJob replaces one job with change's version of it. A job that's gone
// (removed while a step ran) stays gone.
func (s *Store) UpdateJob(id string, change func(Job) Job) error {
	return s.Update(func(st State) State {
		job, ok := st.Job(id)
		if !ok {
			return st
		}
		return st.WithJob(change(job))
	})
}
