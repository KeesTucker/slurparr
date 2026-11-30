// Package musicbrainz searches MusicBrainz and reads the releases slurparr
// tags files from. MusicBrainz allows one request a second per client and
// answers 503 past that, so the client spaces its requests and retries a 503.
package musicbrainz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// userAgent is what MusicBrainz asks clients to send: a name and a contact.
const userAgent = "slurparr ( https://github.com/KeesTucker/slurparr )"

// ErrNotFound is a 404: no such recording, release or release group.
var ErrNotFound = errors.New("not on MusicBrainz")

type Client struct {
	// base is MusicBrainz; coverArtBase the Cover Art Archive.
	base, coverArtBase string
	http               *http.Client
	// gap is the least time between requests; retryAfter is the wait after a 503.
	gap, retryAfter time.Duration

	mu   sync.Mutex
	last time.Time
}

// New talks to base, normally https://musicbrainz.org.
func New(base string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{base: strings.TrimRight(base, "/"), coverArtBase: "https://coverartarchive.org", http: hc, gap: 1100 * time.Millisecond, retryAfter: 5 * time.Second}
}

func (c *Client) get(ctx context.Context, path string, q url.Values, out any) error {
	q.Set("fmt", "json")
	for attempt := 0; ; attempt++ {
		if err := c.wait(ctx); err != nil {
			return err
		}
		retry, err := c.try(ctx, path, q, out)
		if !retry || attempt == 2 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(c.retryAfter):
		}
	}
}

// wait holds a request back until gap has passed since the last one.
func (c *Client) wait(ctx context.Context) error {
	c.mu.Lock()
	next := c.last.Add(c.gap)
	now := time.Now()
	if next.Before(now) {
		next = now
	}
	c.last = next
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Until(next)):
		return nil
	}
}

// try makes one request; retry says it was turned away for going too fast.
func (c *Client) try(ctx context.Context, path string, q url.Values, out any) (retry bool, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path+"?"+q.Encode(), nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusServiceUnavailable:
		return true, fmt.Errorf("GET %s: MusicBrainz is busy (503)", path)
	case resp.StatusCode == http.StatusNotFound:
		return false, ErrNotFound
	case resp.StatusCode/100 != 2:
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return false, fmt.Errorf("GET %s: %s: %s", path, resp.Status, strings.TrimSpace(string(msg)))
	}
	return false, json.NewDecoder(resp.Body).Decode(out)
}

// CoverArt fetches a release's front cover from the Cover Art Archive, 500px.
// No cover is (nil, nil).
func (c *Client) CoverArt(ctx context.Context, releaseID string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.coverArtBase+"/release/"+url.PathEscape(releaseID)+"/front-500", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("cover art for %s: %s", releaseID, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 8<<20))
}

// WithCoverArtBase is c fetching covers from base instead.
func (c *Client) WithCoverArtBase(base string) *Client {
	return &Client{base: c.base, coverArtBase: strings.TrimRight(base, "/"), http: c.http, gap: c.gap, retryAfter: c.retryAfter}
}
