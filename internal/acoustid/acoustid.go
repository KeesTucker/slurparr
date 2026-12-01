// Package acoustid checks what song a file really is, from its sound: fpcalc
// fingerprints it and AcoustID says which MusicBrainz recordings sound like
// that. Soulseek files are named by whoever shares them, and some are named
// wrong.
package acoustid

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// confidentScore is the least AcoustID score taken as knowing the file. Lower
// scores are near misses on other songs.
const confidentScore = 0.85

// lookupGap keeps to AcoustID's 3 requests a second.
const lookupGap = 350 * time.Millisecond

// Client asks AcoustID with an application's API key, from acoustid.org.
type Client struct {
	Key     string
	BaseURL string
	// Fpcalc is chromaprint's fingerprinter, which the image carries.
	Fpcalc string
	HTTP   *http.Client

	mu         sync.Mutex
	lastLookup time.Time
}

// New is a Client on AcoustID's own server.
func New(key string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{Key: key, BaseURL: "https://api.acoustid.org", Fpcalc: "fpcalc", HTTP: httpClient}
}

// Recording is one MusicBrainz recording a file sounds like.
type Recording struct {
	ID      string
	Title   string
	Artists []string
}

// Identify is the recordings path sounds like, of the fingerprints AcoustID is
// confident of. None means AcoustID doesn't know it, which says nothing about
// whether it's the right song.
func (c *Client) Identify(ctx context.Context, path string) ([]Recording, error) {
	duration, fingerprint, err := c.fingerprint(ctx, path)
	if err != nil {
		return nil, err
	}
	c.waitForLookupTurn()
	form := url.Values{
		"client":      {c.Key},
		"meta":        {"recordings"},
		"duration":    {strconv.Itoa(duration)},
		"fingerprint": {fingerprint},
		"format":      {"json"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v2/lookup", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	var answer lookupAnswer
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		return nil, fmt.Errorf("acoustid answered %d: %w", resp.StatusCode, err)
	}
	if answer.Status != "ok" {
		return nil, fmt.Errorf("acoustid: %s", answer.Error.Message)
	}
	return answer.confidentRecordings(), nil
}

type lookupAnswer struct {
	Status string `json:"status"`
	Error  struct {
		Message string `json:"message"`
	} `json:"error"`
	Results []struct {
		Score      float64 `json:"score"`
		Recordings []struct {
			ID      string `json:"id"`
			Title   string `json:"title"`
			Artists []struct {
				Name string `json:"name"`
			} `json:"artists"`
		} `json:"recordings"`
	} `json:"results"`
}

func (a lookupAnswer) confidentRecordings() []Recording {
	var recordings []Recording
	for _, result := range a.Results {
		if result.Score < confidentScore {
			continue
		}
		for _, r := range result.Recordings {
			artists := make([]string, len(r.Artists))
			for i, artist := range r.Artists {
				artists[i] = artist.Name
			}
			recordings = append(recordings, Recording{ID: r.ID, Title: r.Title, Artists: artists})
		}
	}
	return recordings
}

func (c *Client) fingerprint(ctx context.Context, path string) (int, string, error) {
	out, err := exec.CommandContext(ctx, c.Fpcalc, "-json", path).Output()
	if err != nil {
		return 0, "", fmt.Errorf("fpcalc: %w", err)
	}
	var print struct {
		Duration    float64 `json:"duration"`
		Fingerprint string  `json:"fingerprint"`
	}
	if err := json.Unmarshal(out, &print); err != nil || print.Fingerprint == "" {
		return 0, "", fmt.Errorf("fpcalc gave no fingerprint: %s", out)
	}
	return int(print.Duration), print.Fingerprint, nil
}

func (c *Client) waitForLookupTurn() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if wait := lookupGap - time.Since(c.lastLookup); wait > 0 {
		time.Sleep(wait)
	}
	c.lastLookup = time.Now()
}
