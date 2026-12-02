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
	// Workers is how many jobs of each stage move along at once.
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
	s.restartAdoptCutShort(ctx)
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

// workerPools gives each stage slots of its own, so a backlog in one never holds up another. Shared, searches
// waiting on SearchGap held up download checks, and 596 rating rechecks held up the lookups they waited on.
type workerPools map[Stage]chan struct{}

func newWorkerPools(workersEach int) workerPools {
	size := max(workersEach, 1)
	pools := workerPools{}
	for _, stage := range []Stage{StageFinding, StageSearching, StageDownloading, StageFiling, StageRating} {
		pools[stage] = make(chan struct{}, size)
	}
	return pools
}

func (p workerPools) poolFor(job Job) chan struct{} { return p[job.Stage] }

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

// jobsToStep picks the active jobs that are due and not already running, oldest first, and marks them busy.
func (s *Slurper) jobsToStep() []Job {
	now := s.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	jobs := s.Store.Get().Jobs
	oldestLike, hasOldestLike := OldestLikeOnItsWay(jobs)
	var due []Job
	for _, j := range jobs {
		// The prefix also catches 1.6.1's "rating after the older like <title>", whose 30-minute wait goes with it.
		isWaitingOnOlderLikes := j.Stage == StageRating && strings.HasPrefix(j.Note, "rating after ") && j.Lookup != nil
		isWaitDone := !now.Before(j.NextTry)
		if isWaitingOnOlderLikes {
			isWaitDone = !hasOldestLike || !j.Lookup.LikedAt.After(oldestLike.Lookup.LikedAt)
		}
		isDue := j.Stage.IsActive() && isWaitDone && !s.busy[j.ID]
		if isDue {
			due = append(due, j)
		}
	}
	sort.SliceStable(due, func(a, b int) bool { return due[a].Added.Before(due[b].Added) })
	for _, j := range due {
		s.busy[j.ID] = true
	}
	return due
}

// OldestLikeOnItsWay is the oldest liked song still on its way. Every newer like rates after it.
func OldestLikeOnItsWay(jobs []Job) (Job, bool) {
	var oldest Job
	found := false
	for _, j := range jobs {
		isLikeOnItsWay := j.ShouldRate && j.Lookup != nil && j.Stage.IsActive()
		if isLikeOnItsWay && (!found || j.Lookup.LikedAt.Before(oldest.Lookup.LikedAt)) {
			oldest, found = j, true
		}
	}
	return oldest, found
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
