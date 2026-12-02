package slurp

import (
	"context"
	"slices"
	"time"

	"github.com/KeesTucker/slurparr/internal/listenbrainz"
)

// playlistsEvery is how often ListenBrainz's playlist lists are read. New
// weekly playlists land on Monday; an hour's lag is nothing.
const playlistsEvery = time.Hour

// madeForYou are the made-for-you playlists whose songs are downloaded, by
// what made them. The user's own playlists all are.
var madeForYou = map[string]string{
	listenbrainz.PatchWeeklyExploration: "Weekly Exploration",
	listenbrainz.PatchWeeklyJams:        "Weekly Jams",
}

// syncPlaylists queues the songs of new weekly playlists and of the user's
// own playlists, again whenever one of their own changes (songs already
// queued aren't queued twice). A playlist that hit an error is tried again
// next hour.
func (s *Slurper) syncPlaylists(ctx context.Context) {
	now := s.Now()
	isTooSoon := now.Sub(s.Store.Get().PlaylistsAt) < playlistsEvery
	if s.ListenBrainz == nil || s.Config.ListenBrainzUser == "" || isTooSoon {
		return
	}
	_ = s.Store.Update(func(st State) State { st.PlaylistsAt = now; return st })
	user := s.Config.ListenBrainzUser
	made, madeErr := s.ListenBrainz.CreatedFor(ctx, user)
	own, ownErr := s.ListenBrainz.Own(ctx, user)
	for _, err := range []error{madeErr, ownErr} {
		if err != nil {
			s.Log.Warn("reading ListenBrainz playlists", "err", err)
		}
	}
	var mirrors []plexMirror
	isNewestOfItsKind := map[string]bool{}
	for _, pl := range made {
		name, isWanted := madeForYou[pl.Patch]
		if !isWanted {
			continue
		}
		s.syncPlaylist(ctx, pl, name)
		// made is newest first, so each kind's Plex playlist holds this week's.
		if !isNewestOfItsKind[pl.Patch] {
			isNewestOfItsKind[pl.Patch] = true
			mirrors = append(mirrors, plexMirror{title: name, listenBrainzID: pl.ID})
		}
	}
	for _, pl := range own {
		s.syncPlaylist(ctx, pl, pl.Title)
		mirrors = append(mirrors, plexMirror{title: pl.Title, listenBrainzID: pl.ID})
	}
	s.mirrorInPlex(ctx, mirrors)
}

// plexMirror is a ListenBrainz playlist kept in Plex under title.
type plexMirror struct {
	title, listenBrainzID string
}

// mirrorInPlex fills a Plex playlist with each ListenBrainz playlist's songs that are in the library and that Plex
// has scanned, in order, making it if it's missing. Songs still downloading join on a later hour, as Plex finds them.
// A playlist is matched by title, so one made by hand under the same title is taken over.
func (s *Slurper) mirrorInPlex(ctx context.Context, mirrors []plexMirror) {
	isIndexed, _ := s.LibraryStatus()
	if s.Plex == nil || len(mirrors) == 0 || !isIndexed {
		return
	}
	existing, err := s.Plex.AudioPlaylists(ctx)
	if err != nil {
		s.Log.Warn("listing Plex playlists", "err", err)
		return
	}
	plexKeyByTitle := map[string]string{}
	for _, pl := range existing {
		if !pl.IsSmart {
			plexKeyByTitle[pl.Title] = pl.RatingKey
		}
	}
	for _, m := range mirrors {
		s.mirrorOneInPlex(ctx, m, plexKeyByTitle)
	}
}

func (s *Slurper) mirrorOneInPlex(ctx context.Context, m plexMirror, plexKeyByTitle map[string]string) {
	tracks, err := s.ListenBrainz.Tracks(ctx, m.listenBrainzID)
	if err != nil {
		s.Log.Warn("reading a ListenBrainz playlist", "playlist", m.title, "err", err)
		return
	}
	var inLibrary []string
	for _, t := range tracks {
		path, isInLibrary := s.Library.Has(t.RecordingID)
		if isInLibrary && !slices.Contains(inLibrary, path) {
			inLibrary = append(inLibrary, path)
		}
	}
	playlistKey, isInPlex := plexKeyByTitle[m.title]
	isUnchanged := slices.Equal(s.Store.Get().PlexPlaylists[m.title], inLibrary)
	if isInPlex && isUnchanged {
		return
	}
	var trackKeys, foundInPlex []string
	for _, path := range inLibrary {
		song, _ := s.Library.Song(path)
		key, err := s.Plex.TrackKey(ctx, s.plexPath(path), song.Title)
		if err != nil {
			continue
		}
		trackKeys, foundInPlex = append(trackKeys, key), append(foundInPlex, path)
	}
	if len(trackKeys) == 0 {
		return
	}
	if isInPlex {
		err = s.Plex.ReplacePlaylistTracks(ctx, playlistKey, trackKeys)
	} else {
		err = s.Plex.CreatePlaylist(ctx, m.title, trackKeys)
	}
	if err != nil {
		s.Log.Warn("filling a Plex playlist", "playlist", m.title, "err", err)
		return
	}
	// Only the songs Plex had: one it hadn't scanned yet makes the next hour try again.
	_ = s.Store.Update(func(st State) State { return st.WithPlexPlaylist(m.title, foundInPlex) })
	s.Log.Info("filled a Plex playlist", "playlist", m.title, "songs", len(trackKeys), "of", len(tracks))
}

func (s *Slurper) syncPlaylist(ctx context.Context, pl listenbrainz.Playlist, from string) {
	synced, isSynced := s.Store.Get().PlaylistsDone[pl.ID]
	if isSynced && !pl.Modified.After(synced) {
		return
	}
	tracks, err := s.ListenBrainz.Tracks(ctx, pl.ID)
	if err != nil {
		s.Log.Warn("reading a ListenBrainz playlist", "playlist", pl.Title, "err", err)
		return
	}
	added := 0
	for _, t := range tracks {
		if _, err := s.AddSong(t.RecordingID, t.Title, t.Artist, from, false); err == nil {
			added++
		}
	}
	_ = s.Store.Update(func(st State) State { return st.WithPlaylistDone(pl.ID, pl.Modified) })
	s.Log.Info("queued a ListenBrainz playlist", "playlist", pl.Title, "new songs", added)
}
