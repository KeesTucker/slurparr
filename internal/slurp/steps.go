package slurp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/KeesTucker/slurparr/internal/library"
	"github.com/KeesTucker/slurparr/internal/match"
	"github.com/KeesTucker/slurparr/internal/musicbrainz"
	"github.com/KeesTucker/slurparr/internal/plex"
	"github.com/KeesTucker/slurparr/internal/slskd"
	"github.com/KeesTucker/slurparr/internal/tag"
	"github.com/KeesTucker/slurparr/internal/words"
)

const (
	retryAfterError     = 5 * time.Minute
	downloadCheckEvery  = 10 * time.Second
	stalledAfter        = 30 * time.Minute
	syncthingWaitsUntil = 2 * time.Hour
	// ratingWaitsUntil is short because every newer like waits behind a song Plex hasn't found.
	ratingWaitsUntil = time.Hour
	ratingCheckEvery = 5 * time.Minute
	// ratingAfterOlderLikes is a rating's note while an older like is on its way. jobsToStep holds back a job with it
	// till then, so the next like rates the tick after the one before it.
	ratingAfterOlderLikes = "rating after older likes"
	// searchesAllowed is how many times a job searches before giving up:
	// every failed folder sends it back to search.
	searchesAllowed = 4
	// fourStars is Plex's rating out of 10.
	fourStars = 8
)

// find works out the release and its tracks.
func (s *Slurper) find(ctx context.Context, job Job) Job {
	now := s.Now()
	if job.Lookup != nil && job.RecordingID == "" && len(job.Tracks) == 0 {
		rec, err := s.MusicBrainz.FindRecording(ctx, job.Lookup.Artist, job.Lookup.Title)
		switch {
		case errors.Is(err, musicbrainz.ErrNotFound):
			job.Tracks = []WantedTrack{looseTrack(*job.Lookup)}
			return job.moveTo(StageSearching, "not on MusicBrainz: tagged from Spotify's names", now)
		case err != nil:
			return job.waitUntil(now.Add(retryAfterError), "MusicBrainz: "+err.Error())
		}
		job.RecordingID = rec.ID
	}
	if job.IsAlbum() {
		return s.findAlbum(ctx, job)
	}
	if path, isInLibrary := s.Library.Has(job.RecordingID); isInLibrary {
		job.Tracks = []WantedTrack{{Path: path, Tags: tag.Tags{Title: job.Title}}}
		if job.ShouldRate && s.Plex != nil {
			return job.moveTo(StageRating, "already in the library", now)
		}
		return job.moveTo(StageDone, "already in the library", now)
	}
	release, err := s.MusicBrainz.ReleaseOfRecording(ctx, job.RecordingID)
	// A recording on no release 404s forever: on 2026-12-02 Confetti's "Cry" retried it every 5 minutes for hours, every
	// newer like's rating behind it.
	isOnNoRelease := errors.Is(err, musicbrainz.ErrNotFound)
	switch {
	case isOnNoRelease && job.Lookup != nil:
		job.Tracks = []WantedTrack{looseTrack(*job.Lookup)}
		return job.moveTo(StageSearching, "on no release on MusicBrainz: tagged from Spotify's names", now)
	case isOnNoRelease:
		return job.moveTo(StageFailed, "MusicBrainz has the song on no release", now)
	case err != nil:
		return job.waitUntil(now.Add(retryAfterError), "MusicBrainz: "+err.Error())
	}
	medium, track, found := musicbrainz.TrackOf(release, job.RecordingID)
	if !found {
		return job.moveTo(StageFailed, "MusicBrainz lists the song on "+release.Title+" but not in its tracks", now)
	}
	wanted := wantedTrack(release, medium, track)
	job.Tracks = []WantedTrack{wanted}
	job.Title, job.Artist = wanted.Tags.Title, wanted.Tags.Artist
	return job.moveTo(StageSearching, "", now)
}

func (s *Slurper) findAlbum(ctx context.Context, job Job) Job {
	now := s.Now()
	release, err := s.MusicBrainz.ReleaseOfGroup(ctx, job.ReleaseGroupID)
	if err != nil {
		return job.waitUntil(now.Add(retryAfterError), "MusicBrainz: "+err.Error())
	}
	job.Tracks = nil
	for _, m := range release.Media {
		for _, t := range m.Tracks {
			wanted := wantedTrack(release, m, t)
			if path, isInLibrary := s.Library.Has(t.Recording.ID); isInLibrary {
				wanted.Path = path
			}
			job.Tracks = append(job.Tracks, wanted)
		}
	}
	job.Title, job.Artist = release.Title, release.Credits.String()
	if len(job.missingTracks()) == 0 {
		return job.moveTo(StageDone, "already in the library", now)
	}
	return job.moveTo(StageSearching, "", now)
}

// missingTracks are the indexes of the tracks not in the library yet.
func (j Job) missingTracks() []int {
	var missing []int
	for i, t := range j.Tracks {
		if t.Path == "" {
			missing = append(missing, i)
		}
	}
	return missing
}

// search looks for the missing tracks on Soulseek and downloads a sure
// match, or waits for Kees to pick one.
func (s *Slurper) search(ctx context.Context, job Job) Job {
	missing := job.missingTracks()
	switch {
	case len(job.Tracks) == 0:
		return job.moveTo(StageFinding, "", s.Now())
	case len(missing) == 0:
		return job.moveTo(StageDone, "already in the library", s.Now())
	case job.Searches >= searchesAllowed:
		return job.moveTo(StageFailed, fmt.Sprintf("gave up after %d searches", job.Searches), s.Now())
	case strings.TrimSpace(searchText(job, false)) == "":
		// slskd refuses an empty search, so a song with no names retried forever, every newer like's rating behind it.
		return job.moveTo(StageFailed, "no title or artist to search for", s.Now())
	}
	if err := s.waitForSearchTurn(ctx); err != nil {
		return job
	}
	wants := make([]match.Want, 0, len(missing))
	for _, i := range missing {
		t := job.Tracks[i]
		wants = append(wants, match.Want{Artist: artistOf(job, t), Title: t.Tags.Title, Album: t.Tags.Album, Number: t.Tags.TrackNumber, LengthSeconds: t.LengthSeconds})
	}
	responses, err := s.Slskd.Search(ctx, searchText(job, false))
	if err == nil && filesIn(responses) == 0 {
		if err := s.waitForSearchTurn(ctx); err != nil {
			return job
		}
		responses, err = s.Slskd.Search(ctx, searchText(job, true))
	}
	now := s.Now()
	if err != nil {
		return job.waitUntil(now.Add(retryAfterError), err.Error())
	}
	job.Searches++
	skip := map[string]bool{}
	for _, key := range job.Tried {
		skip[key] = true
	}
	candidates := match.Rank(wants, responses, skip)
	// Candidates index the wants; point them back at the job's tracks.
	for ci, c := range candidates {
		files := make(map[int]slskd.File, len(c.Files))
		for wi, f := range c.Files {
			files[missing[wi]] = f
		}
		candidates[ci].Files = files
	}
	hasSureMatch := len(candidates) > 0 && candidates[0].IsSure
	if hasSureMatch {
		return s.startDownload(ctx, job, candidates[0])
	}
	job = job.unfound(now)
	isGivenUp := job.SearchAgainAt.IsZero()
	if len(candidates) == 0 && isGivenUp {
		return job.moveTo(StageFailed, "never turned up on Soulseek in 90 days", now)
	}
	filesFound := filesIn(responses)
	if len(candidates) == 0 && filesFound == 0 {
		return job.moveTo(StageFailed, noteNothingOnSoulseek, now)
	}
	if len(candidates) == 0 {
		files := "files"
		if filesFound == 1 {
			files = "file"
		}
		return job.moveTo(StageFailed, fmt.Sprintf("%s %d %s, none of them the song in FLAC or MP3", noteSoulseekHad, filesFound, files), now)
	}
	job.Candidates = candidates[:min(len(candidates), 8)]
	return job.moveTo(StageChoosing, "no sure match: pick a folder", now)
}

func filesIn(responses []slskd.Response) int {
	files := 0
	for _, r := range responses {
		files += len(r.Files)
	}
	return files
}

// searchText is what to search Soulseek for: the main artist and the title without its features, as words only
// (Soulseek matches every word). isArtistWildcarded gets past the server's excluded phrases, but only when a plain
// search finds nothing: on 2026-12-02, "*oon dont worry" found none of the Boon files "boon don t worry" found.
func searchText(job Job, isArtistWildcarded bool) string {
	t := job.Tracks[job.missingTracks()[0]]
	name := t.Tags.Title
	if job.IsAlbum() || !hasWordSoulseekSearches(name) && t.Tags.Album != "" {
		name = t.Tags.Album
	}
	artist := searchWords(artistOf(job, t))
	if isArtistWildcarded {
		artist = wildcardedWords(artist)
	}
	return strings.Join(append(artist, searchWords(withoutFeatures(name))...), " ")
}

// searchWords splits at apostrophes too: peers split file names there, so "dont" never finds "Don't".
func searchWords(s string) []string {
	return words.Split(strings.NewReplacer("'", " ", "’", " ").Replace(s))
}

// hasWordSoulseekSearches says name has a word longer than a letter. Soulseek skips single letters, so Sir Sly's
// "I.M.G." searched only the wildcarded artist and got thousands of other songs; its album finds it.
func hasWordSoulseekSearches(name string) bool {
	for _, w := range words.Split(withoutFeatures(name)) {
		if len([]rune(w)) > 1 {
			return true
		}
	}
	return false
}

// artistOf is who to search and match a track by: the album's artist for an album, whose folders are named after
// it, and the song's own artist for a song.
func artistOf(job Job, t WantedTrack) string {
	if job.IsAlbum() {
		return t.ArtistFolder
	}
	return t.artistToSearchFor()
}

// wildcardedWords swaps each word's first letter for Soulseek's * wildcard.
// The server keeps a list of excluded phrases, mostly big-label artists
// ("franz ferdinand", "rihanna"), and peers drop any search containing one;
// "*ranz *erdinand" still finds the same files. Words under 3 letters stay
// whole, as a wildcard that short matches too much.
func wildcardedWords(plain []string) []string {
	wildcarded := make([]string, len(plain))
	for i, word := range plain {
		letters := []rune(word)
		isLongEnough := len(letters) >= 3
		if isLongEnough {
			word = "*" + string(letters[1:])
		}
		wildcarded[i] = word
	}
	return wildcarded
}

func withoutFeatures(title string) string {
	lower := strings.ToLower(title)
	for _, marker := range []string{" (feat", " [feat", " feat.", " ft.", " (with ", " (ft"} {
		if i := strings.Index(lower, marker); i > 0 {
			return title[:i]
		}
	}
	return title
}

// Pick downloads the folder Kees chose for a job waiting on one.
func (s *Slurper) Pick(ctx context.Context, jobID string, candidate int) error {
	job, ok := s.Store.Get().Job(jobID)
	if !ok || job.Stage != StageChoosing || candidate < 0 || candidate >= len(job.Candidates) {
		return errors.New("that job isn't waiting for a pick")
	}
	next := s.startDownload(ctx, job, job.Candidates[candidate])
	return s.Store.UpdateJob(jobID, func(Job) Job { return next })
}

func (s *Slurper) startDownload(ctx context.Context, job Job, c match.Candidate) Job {
	now := s.Now()
	files := make([]slskd.File, 0, len(c.Files))
	var total int64
	for _, f := range c.Files {
		files = append(files, f)
		total += f.Size
	}
	// A folder per try, so files from a dropped folder never mix in.
	folder := path.Join(downloadsSubfolder, fmt.Sprintf("%s-%d", job.ID, len(job.Tried)))
	if err := s.Slskd.Download(ctx, c.Username, files, folder); err != nil {
		job.Tried = append(job.Tried, c.Key())
		return job.moveTo(StageSearching, "slskd wouldn't queue it: "+err.Error(), now)
	}
	job.Candidates = nil
	job.Download = &Download{Candidate: c, Folder: folder, Started: now, LastProgress: now, TotalBytes: total}
	return job.found().moveTo(StageDownloading, "", now).waitUntil(now.Add(downloadCheckEvery), "")
}

// checkDownload follows slskd's transfers, then waits for Syncthing to bring
// the files over.
func (s *Slurper) checkDownload(ctx context.Context, job Job) Job {
	now := s.Now()
	d := *job.Download
	transfers, err := s.Slskd.Transfers(ctx, d.Candidate.Username)
	if err != nil {
		return job.waitUntil(now.Add(retryAfterError), err.Error())
	}
	var bytes int64
	allSucceeded := true
	for _, f := range d.Candidate.Files {
		t, isKnown := transfers[f.Filename]
		if isKnown && t.IsFailed() {
			return s.dropFolder(job, "the peer's transfer ended: "+t.State)
		}
		bytes += t.BytesTransferred
		allSucceeded = allSucceeded && isKnown && t.IsSucceeded()
	}
	if bytes > d.Bytes {
		d.Bytes, d.LastProgress = bytes, now
	}
	isStalled := !allSucceeded && now.Sub(d.LastProgress) > stalledAfter
	if isStalled {
		return s.dropFolder(job, "stalled for half an hour")
	}
	if !allSucceeded {
		job.Download = &d
		return job.waitUntil(now.Add(downloadCheckEvery), "")
	}
	if d.TransfersEnded.IsZero() {
		d.TransfersEnded = now
	}
	job.Download = &d
	if _, haveAllArrived := s.arrivedFiles(d); !haveAllArrived {
		if now.Sub(d.TransfersEnded) > syncthingWaitsUntil {
			return job.moveTo(StageFailed, "slskd has it but it never reached "+s.downloadFolder(d), now)
		}
		return job.waitUntil(now.Add(downloadCheckEvery), "waiting for Syncthing")
	}
	return job.moveTo(StageFiling, "", now)
}

// dropFolder marks the folder as failed and sends the job back to search.
func (s *Slurper) dropFolder(job Job, why string) Job {
	job.Tried = append(job.Tried, job.Download.Candidate.Key())
	job.Download = nil
	return job.moveTo(StageSearching, why+"; trying another folder", s.Now())
}

func (s *Slurper) downloadFolder(d Download) string {
	return filepath.Join(s.Config.DownloadsDir, filepath.FromSlash(d.Folder))
}

// arrivedFiles finds each downloaded file here, by track index. slskd may
// rename a file with odd characters, so they're matched by size and
// extension. Syncthing copies to a temp name and renames, so a full-size
// file under a real name is complete.
func (s *Slurper) arrivedFiles(d Download) (map[int]string, bool) {
	entries, err := os.ReadDir(s.downloadFolder(d))
	if err != nil {
		return nil, false
	}
	found := map[int]string{}
	taken := map[string]bool{}
	for i, f := range d.Candidate.Files {
		for _, e := range entries {
			name := e.Name()
			info, err := e.Info()
			isCandidate := err == nil && !e.IsDir() && !strings.HasPrefix(name, ".syncthing.") && !taken[name]
			if isCandidate && info.Size() == f.Size && strings.EqualFold(filepath.Ext(name), "."+f.Extension()) {
				found[i], taken[name] = filepath.Join(s.downloadFolder(d), name), true
				break
			}
		}
	}
	return found, len(found) == len(d.Candidate.Files)
}

// file tags each downloaded file and moves it into the library.
func (s *Slurper) file(ctx context.Context, job Job) Job {
	now := s.Now()
	files := job.Download.Candidate.Files
	var cover []byte
	if releaseID := job.Tracks[firstKey(files)].Tags.ReleaseID; releaseID != "" {
		// No cover is fine; the file keeps whatever it had.
		cover, _ = s.MusicBrainz.CoverArt(ctx, releaseID)
	}
	arrived, haveAllArrived := s.arrivedFiles(*job.Download)
	if !haveAllArrived {
		return job.moveTo(StageDownloading, "the downloaded files went missing", now)
	}
	if why, isAnotherSong := s.anotherSongAmong(ctx, job, arrived); isAnotherSong {
		return s.dropFolder(job, why)
	}
	tracks := append([]WantedTrack(nil), job.Tracks...)
	folders := map[string]bool{}
	for i, f := range files {
		local := arrived[i]
		tags := tracks[i].Tags
		tags.Cover = cover
		if err := tag.Write(local, tags); err != nil {
			return job.moveTo(StageFailed, "tagging: "+err.Error(), now)
		}
		rel := library.RelativePath(tracks[i].ArtistFolder, tags, f.Extension())
		path, err := s.Library.Add(local, rel, tags.RecordingID)
		if err != nil {
			return job.moveTo(StageFailed, "filing: "+err.Error(), now)
		}
		tracks[i].Path = path
		folders[filepath.Dir(path)] = true
		_ = os.Remove(filepath.Dir(local))
	}
	job.Tracks = tracks
	if s.Plex != nil {
		for folder := range folders {
			if err := s.Plex.Scan(ctx, s.plexPath(folder)); err != nil {
				s.Log.Warn("asking Plex to scan", "folder", folder, "err", err)
			}
		}
	}
	missing := len(job.missingTracks())
	note := ""
	if missing > 0 {
		note = fmt.Sprintf("the folder lacked %d of its tracks", missing)
	}
	if job.ShouldRate && s.Plex != nil {
		return job.moveTo(StageRating, note, now).waitUntil(now.Add(time.Minute), note)
	}
	return job.moveTo(StageDone, note, now)
}

// rate gives each of the job's songs four stars once Plex has scanned it in,
// leaving any song already rated by hand. Liked songs are rated in the order
// they were liked, so it waits while an older one is still on its way.
func (s *Slurper) rate(ctx context.Context, job Job) Job {
	now := s.Now()
	if _, isWaiting := s.olderLikedSongOnItsWay(job); isWaiting {
		return job.waitUntil(now, ratingAfterOlderLikes)
	}
	tracks := append([]WantedTrack(nil), job.Tracks...)
	allRated := true
	for i, t := range tracks {
		if t.Path == "" || t.IsRated {
			continue
		}
		_, err := s.Plex.RateUnlessRated(ctx, s.plexPath(t.Path), t.Tags.Title, fourStars)
		switch {
		case err == nil:
			tracks[i].IsRated = true
		case errors.Is(err, plex.ErrTrackNotFound):
			allRated = false
		default:
			job.Tracks = tracks
			return job.waitUntil(now.Add(retryAfterError), err.Error())
		}
	}
	job.Tracks = tracks
	if allRated {
		return job.moveTo(StageDone, "", now)
	}
	if now.Sub(job.Changed) > ratingWaitsUntil {
		return job.moveTo(StageDone, "Plex never scanned it in, so it isn't rated", now)
	}
	return job.waitUntil(now.Add(ratingCheckEvery), "waiting for Plex to scan it in")
}

// olderLikedSongOnItsWay is a song liked before job's that still has work to
// do on its own. One waiting on Kees to pick a folder doesn't hold the rest up.
func (s *Slurper) olderLikedSongOnItsWay(job Job) (Job, bool) {
	if job.Lookup == nil {
		return Job{}, false
	}
	for _, other := range s.Store.Get().Jobs {
		isOlderLike := other.ID != job.ID && other.ShouldRate && other.Lookup != nil &&
			other.Lookup.LikedAt.Before(job.Lookup.LikedAt)
		if isOlderLike && other.Stage.IsActive() {
			return other, true
		}
	}
	return Job{}, false
}

func firstKey(files map[int]slskd.File) int {
	first := -1
	for i := range files {
		if first < 0 || i < first {
			first = i
		}
	}
	return first
}
