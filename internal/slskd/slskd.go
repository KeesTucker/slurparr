// Package slskd searches Soulseek and downloads from it through slskd's API.
package slskd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

type Client struct {
	base   string
	apiKey string
	http   *http.Client
}

// New talks to slskd at base with an API key (slskd's web.authentication.api_keys).
func New(base, apiKey string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{base: strings.TrimRight(base, "/"), apiKey: apiKey, http: hc}
}

// Response is one peer's answer to a search.
type Response struct {
	Username          string `json:"username"`
	HasFreeUploadSlot bool   `json:"hasFreeUploadSlot"`
	QueueLength       int    `json:"queueLength"`
	UploadSpeed       int    `json:"uploadSpeed"`
	Files             []File `json:"files"`
}

// File is a file a peer shares. Filename is its full path on the peer, with
// backslashes.
type File struct {
	Filename   string `json:"filename"`
	Size       int64  `json:"size"`
	BitRate    int    `json:"bitRate"`
	BitDepth   int    `json:"bitDepth"`
	SampleRate int    `json:"sampleRate"`
	// LengthSeconds is 0 when the peer didn't say.
	LengthSeconds int  `json:"length"`
	IsLocked      bool `json:"isLocked"`
}

// Directory is the folder the file is in on the peer.
func (f File) Directory() string {
	i := strings.LastIndex(f.Filename, `\`)
	if i < 0 {
		return ""
	}
	return f.Filename[:i]
}

// Name is the file's name without its folder.
func (f File) Name() string { return f.Filename[strings.LastIndex(f.Filename, `\`)+1:] }

// Extension is the lowercase extension without its dot ("flac").
func (f File) Extension() string { return strings.TrimPrefix(strings.ToLower(path.Ext(f.Name())), ".") }

// Search runs a search and waits for it to finish (slskd stops it after
// searchTimeout), then returns every peer's answer and deletes the search.
func (c *Client) Search(ctx context.Context, text string) ([]Response, error) {
	var started struct {
		ID string `json:"id"`
	}
	body := map[string]any{"searchText": text, "searchTimeout": 15000, "responseLimit": 100, "fileLimit": 10000, "filterResponses": true}
	if err := c.do(ctx, http.MethodPost, "/api/v0/searches", body, &started); err != nil {
		return nil, err
	}
	defer func() {
		_ = c.do(context.WithoutCancel(ctx), http.MethodDelete, "/api/v0/searches/"+url.PathEscape(started.ID), nil, nil)
	}()
	for {
		var state struct {
			IsComplete bool `json:"isComplete"`
		}
		if err := c.do(ctx, http.MethodGet, "/api/v0/searches/"+url.PathEscape(started.ID), nil, &state); err != nil {
			return nil, err
		}
		if state.IsComplete {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	var responses []Response
	err := c.do(ctx, http.MethodGet, "/api/v0/searches/"+url.PathEscape(started.ID)+"/responses", nil, &responses)
	return responses, err
}

// Download queues files from a peer as one batch, saved to destination
// (relative to slskd's downloads folder). Batches need slskd 0.26 or later.
func (c *Client) Download(ctx context.Context, username string, files []File, destination string) error {
	type item struct {
		Filename string `json:"filename"`
		Size     int64  `json:"size"`
	}
	items := make([]item, 0, len(files))
	for _, f := range files {
		items = append(items, item{f.Filename, f.Size})
	}
	batch := map[string]any{
		"username": username,
		"files":    items,
		"options":  map[string]string{"destination": destination},
	}
	return c.do(ctx, http.MethodPost, "/api/v0/transfers/downloads/batches", batch, nil)
}

// Transfer is how one queued download is going.
type Transfer struct {
	Filename         string  `json:"filename"`
	State            string  `json:"state"`
	Size             int64   `json:"size"`
	BytesTransferred int64   `json:"bytesTransferred"`
	PercentComplete  float64 `json:"percentComplete"`
	RequestedAt      string  `json:"requestedAt"` // ISO 8601, so it sorts as text
}

// IsSucceeded says the file arrived whole.
func (t Transfer) IsSucceeded() bool { return t.State == "Completed, Succeeded" }

// IsFailed says the transfer ended without the file: errored, rejected,
// cancelled or timed out.
func (t Transfer) IsFailed() bool {
	return strings.HasPrefix(t.State, "Completed") && !t.IsSucceeded()
}

// Transfers lists the downloads from a peer, by remote filename. A file
// downloaded more than once is its latest try; a peer with none is an empty map.
func (c *Client) Transfers(ctx context.Context, username string) (map[string]Transfer, error) {
	var body struct {
		Directories []struct {
			Files []Transfer `json:"files"`
		} `json:"directories"`
	}
	err := c.do(ctx, http.MethodGet, "/api/v0/transfers/downloads/"+url.PathEscape(username), nil, &body)
	if err != nil && !isNotFound(err) {
		return nil, err
	}
	byName := map[string]Transfer{}
	for _, d := range body.Directories {
		for _, t := range d.Files {
			if earlier, seen := byName[t.Filename]; !seen || t.RequestedAt > earlier.RequestedAt {
				byName[t.Filename] = t
			}
		}
	}
	return byName, nil
}

// Ping checks slskd answers and the key works.
func (c *Client) Ping(ctx context.Context) error {
	return c.do(ctx, http.MethodGet, "/api/v0/application", nil, nil)
}

type statusError struct {
	status int
	msg    string
}

func (e statusError) Error() string { return e.msg }

func isNotFound(err error) bool {
	se, ok := err.(statusError)
	return ok && se.status == http.StatusNotFound
}

func (c *Client) do(ctx context.Context, method, p string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+p, body)
	if err != nil {
		return err
	}
	req.Header.Set("X-API-Key", c.apiKey)
	req.Header.Set("Accept", "application/json")
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return statusError{resp.StatusCode, fmt.Sprintf("slskd %s %s: %s: %s", method, p, resp.Status, strings.TrimSpace(string(msg)))}
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
