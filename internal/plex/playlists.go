package plex

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// Playlist is one of the Plex account's audio playlists.
type Playlist struct {
	RatingKey string `json:"ratingKey"`
	Title     string `json:"title"`
	IsSmart   bool   `json:"smart"`
}

// AudioPlaylists lists the account's audio playlists, smart ones included.
func (c *Client) AudioPlaylists(ctx context.Context) ([]Playlist, error) {
	var body struct {
		MediaContainer struct {
			Metadata []Playlist `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	err := c.do(ctx, http.MethodGet, "/playlists", url.Values{"playlistType": {"audio"}}, &body)
	return body.MediaContainer.Metadata, err
}

// TrackKey is the ratingKey of the track at file (as Plex sees it), found by its title.
func (c *Client) TrackKey(ctx context.Context, file, title string) (string, error) {
	track, err := c.findTrack(ctx, file, title)
	return track.RatingKey, err
}

// CreatePlaylist makes an audio playlist of the tracks, in order. Plex won't make an empty one.
func (c *Client) CreatePlaylist(ctx context.Context, title string, trackKeys []string) error {
	uri, err := c.tracksURI(ctx, trackKeys)
	if err != nil {
		return err
	}
	q := url.Values{"type": {"audio"}, "title": {title}, "smart": {"0"}, "uri": {uri}}
	return c.do(ctx, http.MethodPost, "/playlists", q, nil)
}

// ReplacePlaylistTracks empties the playlist, then fills it with the tracks, in order.
func (c *Client) ReplacePlaylistTracks(ctx context.Context, playlistKey string, trackKeys []string) error {
	uri, err := c.tracksURI(ctx, trackKeys)
	if err != nil {
		return err
	}
	items := "/playlists/" + url.PathEscape(playlistKey) + "/items"
	if err := c.do(ctx, http.MethodDelete, items, url.Values{}, nil); err != nil {
		return err
	}
	return c.do(ctx, http.MethodPut, items, url.Values{"uri": {uri}}, nil)
}

// tracksURI names tracks of this server the way the playlist calls take them.
func (c *Client) tracksURI(ctx context.Context, trackKeys []string) (string, error) {
	if len(trackKeys) == 0 {
		return "", errors.New("a playlist needs a track")
	}
	var identity struct {
		MediaContainer struct {
			MachineIdentifier string `json:"machineIdentifier"`
		} `json:"MediaContainer"`
	}
	if err := c.do(ctx, http.MethodGet, "/identity", url.Values{}, &identity); err != nil {
		return "", err
	}
	server := identity.MediaContainer.MachineIdentifier
	return "server://" + server + "/com.plexapp.plugins.library/library/metadata/" + strings.Join(trackKeys, ","), nil
}
