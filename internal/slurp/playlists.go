package slurp

import (
	"context"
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
	for _, pl := range made {
		if name, isWanted := madeForYou[pl.Patch]; isWanted {
			s.syncPlaylist(ctx, pl, name)
		}
	}
	for _, pl := range own {
		s.syncPlaylist(ctx, pl, pl.Title)
	}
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
