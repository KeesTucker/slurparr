package slurp

import (
	"context"
	"time"
)

// likedSongsEvery is how often the liked songs are read. A sync reads till a
// page it has seen, so it's a request or two.
const likedSongsEvery = time.Hour

// LinkSpotify trades the code Spotify's login sent back for the refresh token
// every sync reads with, and syncs straight away.
func (s *Slurper) LinkSpotify(ctx context.Context, code string) error {
	refreshToken, err := s.Spotify.Link(ctx, code)
	if err != nil {
		return err
	}
	return s.Store.Update(func(st State) State {
		st.Spotify.RefreshToken, st.Spotify.Problem, st.Spotify.SyncedAt = refreshToken, "", time.Time{}
		return st
	})
}

// UnlinkSpotify forgets the account, keeping the songs it saw.
func (s *Slurper) UnlinkSpotify() error {
	return s.Store.Update(func(st State) State {
		st.Spotify.RefreshToken, st.Spotify.Problem = "", ""
		return st
	})
}

// SyncLikedSongsNow has the next pass sync, however recent the last.
func (s *Slurper) SyncLikedSongsNow() error {
	return s.Store.Update(func(st State) State { st.Spotify.SyncedAt = time.Time{}; return st })
}

// syncLikedSongs queues the songs liked since the last sync. One that fails
// keeps its reason for the page and is tried again next hour.
func (s *Slurper) syncLikedSongs(ctx context.Context) {
	now := s.Now()
	link := s.Store.Get().Spotify
	isTooSoon := now.Sub(link.SyncedAt) < likedSongsEvery
	if s.Spotify == nil || !link.IsLinked() || isTooSoon {
		return
	}
	_ = s.Store.Update(func(st State) State { st.Spotify.SyncedAt = now; return st })
	known := s.knownLikedSongs()
	tracks, refreshToken, err := s.Spotify.LikedSongs(ctx, link.RefreshToken, func(uri string) bool { return known[uri] })
	problem := ""
	if err != nil {
		problem = err.Error()
		s.Log.Warn("reading Spotify liked songs", "err", err)
	}
	added, queueErr := s.queueLikedSongs(tracks)
	if queueErr != nil {
		s.Log.Warn("queueing Spotify liked songs", "err", queueErr)
	}
	_ = s.Store.Update(func(st State) State {
		isStillLinked := st.Spotify.IsLinked()
		if isStillLinked {
			st.Spotify.RefreshToken = refreshToken
		}
		st.Spotify.Problem = problem
		return st
	})
	if added > 0 {
		s.Log.Info("queued Spotify liked songs", "new songs", added)
	}
}

// knownLikedSongKeys are the liked songs seen before or in the queue, by likedSongKey.
func (s *Slurper) knownLikedSongKeys() map[string]bool {
	st := s.Store.Get()
	known := make(map[string]bool, len(st.Spotify.SeenSongs))
	for song := range st.Spotify.SeenSongs {
		known[song] = true
	}
	for _, j := range st.Jobs {
		if j.Lookup != nil {
			known[likedSongKey(j.Lookup.Artist, j.Lookup.Title)] = true
		}
	}
	return known
}

// knownLikedSongs are the liked songs seen before or in the queue, by URI.
func (s *Slurper) knownLikedSongs() map[string]bool {
	st := s.Store.Get()
	known := make(map[string]bool, len(st.Spotify.Seen))
	for uri := range st.Spotify.Seen {
		known[uri] = true
	}
	for _, j := range st.Jobs {
		if j.Lookup != nil {
			known[j.Lookup.SpotifyURI] = true
		}
	}
	return known
}
