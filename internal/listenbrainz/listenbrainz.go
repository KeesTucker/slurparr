// Package listenbrainz reads the playlists ListenBrainz makes for a user
// (Weekly Exploration, Weekly Jams). A token is only needed for private ones.
package listenbrainz

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// PatchWeeklyExploration and PatchWeeklyJams are the source_patch of the
	// two weekly playlists: new music, and music you already play.
	PatchWeeklyExploration = "weekly-exploration"
	PatchWeeklyJams        = "weekly-jams"
)

type Client struct {
	base  string
	http  *http.Client
	token string
}

// New talks to base, normally https://api.listenbrainz.org.
func New(base string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{base: strings.TrimRight(base, "/"), http: hc}
}

// WithToken returns a client that also sees the user's private playlists.
func (c *Client) WithToken(token string) *Client {
	withToken := *c
	withToken.token = token
	return &withToken
}

// Playlist is one playlist, without its tracks.
type Playlist struct {
	ID    string // the playlist's MBID
	Title string
	// Patch is what made it: PatchWeeklyExploration, PatchWeeklyJams, ...
	// Empty for a playlist the user made.
	Patch    string
	Created  time.Time
	Modified time.Time
}

// Track is one track of a playlist. RecordingID is its MusicBrainz recording.
type Track struct {
	RecordingID string
	Title       string
	Artist      string
	Album       string
}

type jspfPlaylist struct {
	Identifier string    `json:"identifier"`
	Title      string    `json:"title"`
	Date       time.Time `json:"date"`
	Extension  map[string]struct {
		LastModifiedAt     time.Time `json:"last_modified_at"`
		AdditionalMetadata struct {
			AlgorithmMetadata struct {
				SourcePatch string `json:"source_patch"`
			} `json:"algorithm_metadata"`
		} `json:"additional_metadata"`
	} `json:"extension"`
	Track []struct {
		// Identifier is a list of URLs, or one URL in older playlists.
		Identifier json.RawMessage `json:"identifier"`
		Title      string          `json:"title"`
		Creator    string          `json:"creator"`
		Album      string          `json:"album"`
	} `json:"track"`
}

// CreatedFor lists the playlists ListenBrainz made for user, newest first.
// They're always public.
func (c *Client) CreatedFor(ctx context.Context, user string) ([]Playlist, error) {
	return c.playlists(ctx, "/1/user/"+url.PathEscape(user)+"/playlists/createdfor")
}

// Own lists the playlists user made or saved. With the user's own token
// it includes their private ones.
func (c *Client) Own(ctx context.Context, user string) ([]Playlist, error) {
	return c.playlists(ctx, "/1/user/"+url.PathEscape(user)+"/playlists")
}

func (c *Client) playlists(ctx context.Context, path string) ([]Playlist, error) {
	var body struct {
		Playlists []struct {
			Playlist jspfPlaylist `json:"playlist"`
		} `json:"playlists"`
	}
	if err := c.get(ctx, path+"?count=100", &body); err != nil {
		return nil, err
	}
	out := make([]Playlist, 0, len(body.Playlists))
	for _, p := range body.Playlists {
		out = append(out, Playlist{
			ID:       lastPathPart(p.Playlist.Identifier),
			Title:    p.Playlist.Title,
			Patch:    sourcePatch(p.Playlist),
			Created:  p.Playlist.Date,
			Modified: lastModified(p.Playlist),
		})
	}
	return out, nil
}

// lastModified is when the playlist last changed, or when it was made.
func lastModified(p jspfPlaylist) time.Time {
	for _, ext := range p.Extension {
		if !ext.LastModifiedAt.IsZero() {
			return ext.LastModifiedAt
		}
	}
	return p.Date
}

// Tracks returns a playlist's tracks. Tracks with no recording are left out.
func (c *Client) Tracks(ctx context.Context, playlistID string) ([]Track, error) {
	var body struct {
		Playlist jspfPlaylist `json:"playlist"`
	}
	if err := c.get(ctx, "/1/playlist/"+url.PathEscape(playlistID), &body); err != nil {
		return nil, err
	}
	var out []Track
	for _, t := range body.Playlist.Track {
		id := recordingID(t.Identifier)
		if id == "" {
			continue
		}
		out = append(out, Track{RecordingID: id, Title: t.Title, Artist: t.Creator, Album: t.Album})
	}
	return out, nil
}

func sourcePatch(p jspfPlaylist) string {
	for _, ext := range p.Extension {
		if s := ext.AdditionalMetadata.AlgorithmMetadata.SourcePatch; s != "" {
			return s
		}
	}
	return ""
}

func recordingID(raw json.RawMessage) string {
	var urls []string
	if err := json.Unmarshal(raw, &urls); err != nil {
		var one string
		if json.Unmarshal(raw, &one) != nil {
			return ""
		}
		urls = []string{one}
	}
	for _, u := range urls {
		if strings.Contains(u, "musicbrainz.org/recording/") {
			return lastPathPart(u)
		}
	}
	return ""
}

func lastPathPart(u string) string {
	u = strings.TrimRight(u, "/")
	return u[strings.LastIndex(u, "/")+1:]
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Token "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("GET %s: %s: %s", path, resp.Status, strings.TrimSpace(string(msg)))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
