package slurp

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/KeesTucker/slurparr/internal/acoustid"
	"github.com/KeesTucker/slurparr/internal/library"
	"github.com/KeesTucker/slurparr/internal/listenbrainz"
	"github.com/KeesTucker/slurparr/internal/musicbrainz"
	"github.com/KeesTucker/slurparr/internal/plex"
	"github.com/KeesTucker/slurparr/internal/slskd"
	"github.com/KeesTucker/slurparr/internal/spotify"
)

// Config is where things are, as slurparr's container sees them.
type Config struct {
	// DownloadsDir is where slskd's downloads land here (through Syncthing):
	// slskd puts each in a folder named after the peer's folder.
	DownloadsDir string
	// PlexLibraryRoot is the library's root as Plex sees it.
	PlexLibraryRoot  string
	ListenBrainzUser string
	// Workers is how many searches move along at once, and again how many
	// other steps (download checks, filing, lookups).
	Workers int
	// SearchGap spaces Soulseek searches: the server kicks clients that
	// search too often.
	SearchGap time.Duration
}

// Slurper moves jobs along. Plex, ListenBrainz, Spotify and AcoustID are nil when not set up.
type Slurper struct {
	Store        *Store
	Library      *library.Library
	MusicBrainz  *musicbrainz.Client
	Slskd        *slskd.Client
	Plex         *plex.Client
	ListenBrainz *listenbrainz.Client
	Spotify      *spotify.Client
	AcoustID     *acoustid.Client
	Config       Config
	Log          *slog.Logger
	Now          func() time.Time

	mu         sync.Mutex
	busy       map[string]bool
	lastSearch time.Time
	untagged   []string
	indexed    bool
}

// Run works through the jobs until ctx ends.
func (s *Slurper) Run(ctx context.Context) {
	s.busy = map[string]bool{}
	go s.indexLibrary()
	pools := newWorkerPools(s.Config.Workers)
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	var lastSweep time.Time
	for {
		s.syncPlaylists(ctx)
		s.syncLikedSongs(ctx)
		s.searchAgainWhereDue()
		isSweepDue := s.Now().Sub(lastSweep) > sweepEvery
		if isSweepDue {
			lastSweep = s.Now()
			s.sweepDownloads()
		}
		for _, job := range s.jobsToStep() {
			s.startStep(ctx, job, pools)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// workerPools splits the workers in two. Searches wait their turn on
// SearchGap while holding a slot, so a long search backlog filled every slot
// and download checks waited a whole pass between looks.
type workerPools struct {
	searches chan struct{}
	others   chan struct{}
}

func newWorkerPools(workersEach int) workerPools {
	size := max(workersEach, 1)
	return workerPools{searches: make(chan struct{}, size), others: make(chan struct{}, size)}
}

func (p workerPools) poolFor(job Job) chan struct{} {
	if job.Stage == StageSearching {
		return p.searches
	}
	return p.others
}

// startStep steps job in the background if its pool has a free slot. With
// none, the job is let go and comes round again on the next tick, so a full
// pool never holds up the rest.
func (s *Slurper) startStep(ctx context.Context, job Job, pools workerPools) bool {
	pool := pools.poolFor(job)
	select {
	case pool <- struct{}{}:
	default:
		s.setBusy(job.ID, false)
		return false
	}
	go func() {
		defer func() { <-pool; s.setBusy(job.ID, false) }()
		defer s.failOnPanic(job)
		s.step(ctx, job)
	}()
	return true
}

func (s *Slurper) indexLibrary() {
	untagged, err := s.Library.Index()
	if err != nil {
		s.Log.Error("reading the library", "err", err)
	}
	s.mu.Lock()
	s.untagged, s.indexed = untagged, true
	s.mu.Unlock()
	s.Log.Info("library read", "untagged", len(untagged))
}

// LibraryStatus says whether the library's been read, and which files have
// no MusicBrainz IDs.
func (s *Slurper) LibraryStatus() (isIndexed bool, untagged []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.indexed, s.untagged
}

// jobsToStep picks the active jobs that are due and not already running, oldest first, and marks them busy. Ratings
// go after the rest: they're only waiting, and taking slots first they starved the lookups they waited on.
func (s *Slurper) jobsToStep() []Job {
	now := s.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	var due []Job
	for _, j := range s.Store.Get().Jobs {
		isDue := j.Stage.IsActive() && !now.Before(j.NextTry) && !s.busy[j.ID]
		if isDue {
			due = append(due, j)
		}
	}
	sort.SliceStable(due, func(a, b int) bool {
		isRatingA, isRatingB := due[a].Stage == StageRating, due[b].Stage == StageRating
		if isRatingA != isRatingB {
			return isRatingB
		}
		return due[a].Added.Before(due[b].Added)
	})
	for _, j := range due {
		s.busy[j.ID] = true
	}
	return due
}

func (s *Slurper) setBusy(id string, isBusy bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if isBusy {
		s.busy[id] = true
	} else {
		delete(s.busy, id)
	}
}

func (s *Slurper) step(ctx context.Context, job Job) {
	var next Job
	switch job.Stage {
	case StageFinding:
		next = s.find(ctx, job)
	case StageSearching:
		next = s.search(ctx, job)
	case StageDownloading:
		next = s.checkDownload(ctx, job)
	case StageFiling:
		next = s.file(ctx, job)
	case StageRating:
		next = s.rate(ctx, job)
	default:
		return
	}
	if err := s.Store.UpdateJob(job.ID, func(Job) Job { return next }); err != nil {
		s.Log.Error("saving the state", "err", err)
	}
}

// failOnPanic fails a job whose step panicked, so one bad job can't stop the
// rest.
func (s *Slurper) failOnPanic(job Job) {
	recovered := recover()
	if recovered == nil {
		return
	}
	s.Log.Error("a job's step panicked", "job", job.ID, "stage", job.Stage, "panic", recovered)
	_ = s.Store.UpdateJob(job.ID, func(j Job) Job {
		return j.moveTo(StageFailed, fmt.Sprintf("slurparr hit a bug at %s: %v", j.Stage, recovered), s.Now())
	})
}

// waitForSearchTurn blocks until the search gap has passed since the last search.
func (s *Slurper) waitForSearchTurn(ctx context.Context) error {
	s.mu.Lock()
	next := s.lastSearch.Add(s.Config.SearchGap)
	if now := time.Now(); next.Before(now) {
		next = now
	}
	s.lastSearch = next
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Until(next)):
		return nil
	}
}

// plexPath is a library file's path as Plex sees it.
func (s *Slurper) plexPath(path string) string {
	rel, err := filepath.Rel(s.Library.Root, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return path
	}
	return filepath.Join(s.Config.PlexLibraryRoot, rel)
}
