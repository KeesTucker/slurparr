package slurp

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/KeesTucker/slurparr/internal/library"
	"github.com/KeesTucker/slurparr/internal/musicbrainz"
	"github.com/KeesTucker/slurparr/internal/tag"
)

// Adopt is how the one-off pass over the existing library went: each file
// with MusicBrainz IDs is re-tagged from MusicBrainz and moved into
// slurparr's layout.
type Adopt struct {
	IsRunning bool      `json:"isRunning"`
	Started   time.Time `json:"started,omitzero"`
	Finished  time.Time `json:"finished,omitzero"`
	Total     int       `json:"total"`
	Checked   int       `json:"checked"`
	Moved     int       `json:"moved"`
	// Skipped are files left as they were, with why, by library path.
	Skipped map[string]string `json:"skipped,omitempty"`
}

// StartAdopt runs the adopt pass in the background, unless it's running.
func (s *Slurper) StartAdopt(ctx context.Context) error {
	if s.Store.Get().Adopt.IsRunning {
		return errors.New("already adopting")
	}
	err := s.Store.Update(func(st State) State {
		st.Adopt = Adopt{IsRunning: true, Started: s.Now()}
		return st
	})
	if err == nil {
		go s.adopt(ctx)
	}
	return err
}

// restartAdoptCutShort starts again an adopt a restart cut short. The pass lives in memory but its running flag is
// saved, so after a deploy it showed as running forever and no new one could start. Files already moved are skipped.
func (s *Slurper) restartAdoptCutShort(ctx context.Context) {
	wasCutShort := s.Store.Get().Adopt.IsRunning
	if !wasCutShort {
		return
	}
	s.updateAdopt(func(Adopt) Adopt { return Adopt{IsRunning: true, Started: s.Now()} })
	go s.adopt(ctx)
}

func (s *Slurper) adopt(ctx context.Context) {
	byRelease := map[string][]adoptFile{}
	var toLookUp []namedFile
	skipped := map[string]string{}
	total := 0
	_ = filepath.WalkDir(s.Library.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		ids, err := tag.Read(path)
		if errors.Is(err, tag.ErrUnsupported) {
			return nil
		}
		total++
		switch {
		case err != nil:
			skipped[path] = "can't read its tags: " + err.Error()
		case !ids.HasMusicBrainzIDs() && (ids.Title == "" || ids.Artist == ""):
			skipped[path] = "no MusicBrainz IDs, and no title and artist to look up"
		case !ids.HasMusicBrainzIDs():
			toLookUp = append(toLookUp, namedFile{path, ids.Title, ids.Artist})
		default:
			byRelease[ids.ReleaseID] = append(byRelease[ids.ReleaseID], adoptFile{path, ids.RecordingID})
		}
		return nil
	})
	s.updateAdopt(func(a Adopt) Adopt { a.Total, a.Checked, a.Skipped = total, len(skipped), skipped; return a })

	for releaseID, files := range byRelease {
		if ctx.Err() != nil {
			break
		}
		release, err := s.MusicBrainz.Release(ctx, releaseID)
		cover, _ := s.MusicBrainz.CoverArt(ctx, releaseID)
		for _, f := range files {
			moved, why := s.adoptFile(f, release, err, cover)
			s.updateAdopt(func(a Adopt) Adopt {
				a.Checked++
				if moved {
					a.Moved++
				}
				if why != "" {
					a.Skipped = withEntry(a.Skipped, f.path, why)
				}
				return a
			})
		}
	}
	for _, f := range toLookUp {
		if ctx.Err() != nil {
			break
		}
		moved, why := s.adoptByName(ctx, f)
		s.updateAdopt(func(a Adopt) Adopt {
			a.Checked++
			if moved {
				a.Moved++
			}
			if why != "" {
				a.Skipped = withEntry(a.Skipped, f.path, why)
			}
			return a
		})
	}
	s.updateAdopt(func(a Adopt) Adopt { a.IsRunning, a.Finished = false, s.Now(); return a })
	if s.Plex != nil {
		_ = s.Plex.Scan(ctx, s.Config.PlexLibraryRoot)
	}
	go s.indexLibrary()
}

type adoptFile struct{ path, recordingID string }

// namedFile is a file without MusicBrainz IDs, by the title and artist in its tags.
type namedFile struct{ path, title, artist string }

// adoptByName looks a file up by its title and artist, like a liked song, then adopts it as the recording found.
// Songs MusicBrainz didn't know when they were filed get their IDs this way once it does.
func (s *Slurper) adoptByName(ctx context.Context, f namedFile) (moved bool, why string) {
	rec, err := s.MusicBrainz.FindRecording(ctx, f.artist, f.title)
	switch {
	case errors.Is(err, musicbrainz.ErrNotFound):
		return false, "no MusicBrainz IDs, and MusicBrainz has no " + f.title + " by " + f.artist
	case err != nil:
		return false, "MusicBrainz: " + err.Error()
	}
	release, err := s.MusicBrainz.ReleaseOfRecording(ctx, rec.ID)
	var cover []byte
	if err == nil {
		cover, _ = s.MusicBrainz.CoverArt(ctx, release.ID)
	}
	return s.adoptFile(adoptFile{f.path, rec.ID}, release, err, cover)
}

// adoptFile re-tags one file and moves it if its path changed. why says why
// it was skipped.
func (s *Slurper) adoptFile(f adoptFile, release musicbrainz.Release, releaseErr error, cover []byte) (moved bool, why string) {
	if releaseErr != nil {
		return false, "MusicBrainz: " + releaseErr.Error()
	}
	medium, track, found := musicbrainz.TrackOf(release, f.recordingID)
	if !found {
		return false, "its recording isn't on its release any more"
	}
	wanted := wantedTrack(release, medium, track)
	tags := wanted.Tags
	tags.Cover = cover
	if err := tag.Write(f.path, tags); err != nil {
		return false, "tagging: " + err.Error()
	}
	rel := library.RelativePath(wanted.ArtistFolder, tags, filepath.Ext(f.path))
	if filepath.Join(s.Library.Root, rel) == f.path {
		return false, ""
	}
	if _, err := s.Library.Add(f.path, rel, f.recordingID); err != nil {
		return false, "moving: " + err.Error()
	}
	s.Library.RemoveEmptyFolders(filepath.Dir(f.path))
	return true, ""
}

func (s *Slurper) updateAdopt(change func(Adopt) Adopt) {
	_ = s.Store.Update(func(st State) State { st.Adopt = change(st.Adopt); return st })
}

func withEntry(m map[string]string, key, value string) map[string]string {
	next := make(map[string]string, len(m)+1)
	for k, v := range m {
		next[k] = v
	}
	next[key] = value
	return next
}
