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
	"unicode"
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

// RateUnlessRated gives the track at file (as Plex sees it) a rating out of
// 10, Plexamp's stars being halves so 8 is four stars, unless it has one
// already: a rating given by hand stays. It says whether it rated.
func (c *Client) RateUnlessRated(ctx context.Context, file, title string, rating int) (bool, error) {
	track, err := c.findTrack(ctx, file, title)
	if err != nil {
		return false, err
	}
	if track.isRated() {
		return false, nil
	}
	q := url.Values{"key": {track.RatingKey}, "identifier": {"com.plexapp.plugins.library"}, "rating": {fmt.Sprint(rating)}}
	return true, c.do(ctx, http.MethodPut, "/:/rate", q, nil)
}

// plexTrack is a track's ratingKey and its user rating, nil when unrated.
type plexTrack struct {
	RatingKey  string   `json:"ratingKey"`
	UserRating *float64 `json:"userRating"`
}

// isRated says the track has a rating. Plex keeps a cleared one as 0, or
// drops it.
func (t plexTrack) isRated() bool { return t.UserRating != nil && *t.UserRating > 0 }

// findTrack finds a track by title, then by file, since Plex can't look a track up by its path. Missing on the
// whole title it tries the title's longest word: Plex had "I’m Waiting for the Man" with a curly apostrophe, the
// search asked for Spotify's "I'm", and every newer like waited 6 hours behind it.
func (c *Client) findTrack(ctx context.Context, file, title string) (plexTrack, error) {
	track, err := c.findTrackTitled(ctx, file, title)
	longestWord := longestWordOf(title)
	isWorthAnotherTry := errors.Is(err, ErrTrackNotFound) && longestWord != "" && longestWord != title
	if isWorthAnotherTry {
		return c.findTrackTitled(ctx, file, longestWord)
	}
	return track, err
}

// longestWordOf is title's longest run of letters and digits, "" with none.
func longestWordOf(title string) string {
	longest := ""
	for _, word := range strings.FieldsFunc(title, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len([]rune(word)) > len([]rune(longest)) {
			longest = word
		}
	}
	return longest
}

// findTrackTitled asks Plex for tracks whose title holds titled and picks the one at file.
func (c *Client) findTrackTitled(ctx context.Context, file, titled string) (plexTrack, error) {
	var body struct {
		MediaContainer struct {
			Metadata []struct {
				RatingKey  string   `json:"ratingKey"`
				UserRating *float64 `json:"userRating"`
				Media      []struct {
					Part []struct {
						File string `json:"file"`
					} `json:"Part"`
				} `json:"Media"`
			} `json:"Metadata"`
		} `json:"MediaContainer"`
	}
	q := url.Values{"type": {"10"}, "title": {titled}}
	if err := c.do(ctx, http.MethodGet, "/library/sections/"+c.sectionID+"/all", q, &body); err != nil {
		return plexTrack{}, err
	}
	for _, m := range body.MediaContainer.Metadata {
		for _, media := range m.Media {
			for _, p := range media.Part {
				if p.File == file {
					return plexTrack{RatingKey: m.RatingKey, UserRating: m.UserRating}, nil
				}
			}
		}
	}
	return plexTrack{}, ErrTrackNotFound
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
