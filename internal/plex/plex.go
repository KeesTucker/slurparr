// Package plex tells Plex to scan new music and rates tracks.
package plex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrTrackNotFound is a file Plex hasn't scanned in yet.
var ErrTrackNotFound = errors.New("plex doesn't have the track yet")

type Client struct {
	base, token, sectionID string
	http                   *http.Client
}

// New talks to Plex at base, for the music library with sectionID.
func New(base, token, sectionID string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{base: strings.TrimRight(base, "/"), token: token, sectionID: sectionID, http: hc}
}

// Scan asks Plex to scan one folder (as Plex sees it).
func (c *Client) Scan(ctx context.Context, folder string) error {
	q := url.Values{"path": {folder}}
	return c.do(ctx, http.MethodGet, "/library/sections/"+c.sectionID+"/refresh", q, nil)
}

// Rate gives the track at file (as Plex sees it) a rating out of 10:
// Plexamp's stars are halves, so 8 is four stars.
func (c *Client) Rate(ctx context.Context, file, title string, rating int) error {
	key, err := c.trackKey(ctx, file, title)
	if err != nil {
		return err
	}
	q := url.Values{"key": {key}, "identifier": {"com.plexapp.plugins.library"}, "rating": {fmt.Sprint(rating)}}
	return c.do(ctx, http.MethodPut, "/:/rate", q, nil)
}

// trackKey finds a track's ratingKey by title, then by file, since Plex
// can't look a track up by its path.
func (c *Client) trackKey(ctx context.Context, file, title string) (string, error) {
	var body struct {
		MediaContainer struct {
			Metadata []struct {
				RatingKey string `json:"ratingKey"`
				Media     []struct {
					Part []struct {
						File string `json:"file"`
					} `json:"Part"`
				} `json:"Media"`
			} `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	q := url.Values{"type": {"10"}, "title": {title}}
	if err := c.do(ctx, http.MethodGet, "/library/sections/"+c.sectionID+"/all", q, &body); err != nil {
		return "", err
	}
	for _, m := range body.MediaContainer.Metadata {
		for _, media := range m.Media {
			for _, p := range media.Part {
				if p.File == file {
					return m.RatingKey, nil
				}
			}
		}
	}
	return "", ErrTrackNotFound
}

func (c *Client) do(ctx context.Context, method, path string, q url.Values, out any) error {
	q.Set("X-Plex-Token", c.token)
	req, err := http.NewRequestWithContext(ctx, method, c.base+path+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("plex %s %s: %s: %s", method, path, resp.Status, strings.TrimSpace(string(msg)))
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
