// Package spotify reads liked songs from Spotify's Web API. Reading a library
// needs the user's say-so, so the app is linked once through Spotify's login
// (AuthorizeURL, then Link with the code it sends back), and the refresh token
// that gives reads every sync after.
package spotify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Track is one liked song as Spotify names it. Artist is every artist joined
// with commas, the first the main one. URI is "spotify:track:...". LikedAt is
// when it was liked.
type Track struct {
	Artist  string
	Album   string
	Title   string
	URI     string
	LikedAt time.Time
}

// scope is all slurparr asks for: reading the liked songs.
const scope = "user-library-read"

// likedSongsPageSize is the most /me/tracks hands out a page.
const likedSongsPageSize = 50

// mostRateLimitWaits is how many 429s in a row a read waits out before giving
// up till the next sync.
const mostRateLimitWaits = 3

// Client is a Spotify app's client ID and secret, from its developer
// dashboard, and the URL Spotify sends the login back to, which the app must
// list as a redirect URI.
type Client struct {
	ID          string
	Secret      string
	RedirectURL string
	AccountsURL string
	APIURL      string
	HTTP        *http.Client
}

// New is a Client on Spotify's own servers.
func New(id, secret, redirectURL string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{ID: id, Secret: secret, RedirectURL: redirectURL,
		AccountsURL: "https://accounts.spotify.com", APIURL: "https://api.spotify.com", HTTP: httpClient}
}

// AuthorizeURL is Spotify's login page for linking the app, which sends the
// browser back to RedirectURL with a code and state.
func (c *Client) AuthorizeURL(state string) string {
	query := url.Values{
		"client_id":     {c.ID},
		"response_type": {"code"},
		"redirect_uri":  {c.RedirectURL},
		"scope":         {scope},
		"state":         {state},
	}
	return c.AccountsURL + "/authorize?" + query.Encode()
}

// Link trades the code Spotify sent back for a refresh token.
func (c *Client) Link(ctx context.Context, code string) (string, error) {
	tokens, err := c.askForTokens(ctx, url.Values{
		"grant_type":   {"authorization_code"},
		"code":         {code},
		"redirect_uri": {c.RedirectURL},
	})
	if err != nil {
		return "", err
	}
	if tokens.RefreshToken == "" {
		return "", errors.New("spotify sent no refresh token")
	}
	return tokens.RefreshToken, nil
}

// LikedSongs reads the liked songs, newest first as Spotify lists them, stopping after the first
// page whose songs isSeen already knows: everything after it was liked
// earlier. It returns the refresh token to keep, which Spotify sometimes
// swaps for a new one.
func (c *Client) LikedSongs(ctx context.Context, refreshToken string, isSeen func(uri string) bool) ([]Track, string, error) {
	tokens, err := c.askForTokens(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}})
	if err != nil {
		return nil, refreshToken, err
	}
	if tokens.RefreshToken != "" {
		refreshToken = tokens.RefreshToken
	}
	var liked []Track
	next := fmt.Sprintf("%s/v1/me/tracks?limit=%d", c.APIURL, likedSongsPageSize)
	for next != "" {
		page, err := c.readLikedSongsPage(ctx, next, tokens.AccessToken)
		if err != nil {
			return liked, refreshToken, err
		}
		isPageAllSeen := true
		for _, item := range page.Items {
			track := item.Track.asTrack()
			track.LikedAt = item.AddedAt
			if track.URI == "" {
				continue
			}
			isPageAllSeen = isPageAllSeen && isSeen(track.URI)
			liked = append(liked, track)
		}
		if isPageAllSeen {
			break
		}
		next = page.Next
	}
	return liked, refreshToken, nil
}

type tokenAnswer struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
}

func (c *Client) askForTokens(ctx context.Context, form url.Values) (tokenAnswer, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.AccountsURL+"/api/token", strings.NewReader(form.Encode()))
	if err != nil {
		return tokenAnswer{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetBasicAuth(c.ID, c.Secret)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return tokenAnswer{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		var problem struct {
			Error       string `json:"error"`
			Description string `json:"error_description"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&problem)
		return tokenAnswer{}, fmt.Errorf("spotify's token endpoint answered %d: %s %s", resp.StatusCode, problem.Error, problem.Description)
	}
	var tokens tokenAnswer
	if err := json.NewDecoder(resp.Body).Decode(&tokens); err != nil {
		return tokenAnswer{}, err
	}
	return tokens, nil
}

type likedSongsPage struct {
	Items []struct {
		AddedAt time.Time `json:"added_at"`
		Track   apiTrack  `json:"track"`
	} `json:"items"`
	Next string `json:"next"`
}

type apiTrack struct {
	Name  string `json:"name"`
	URI   string `json:"uri"`
	Album struct {
		Name string `json:"name"`
	} `json:"album"`
	Artists []struct {
		Name string `json:"name"`
	} `json:"artists"`
}

// asTrack joins the artists with bare commas, as the account data export did,
// which looseTrack splits again.
func (t apiTrack) asTrack() Track {
	names := make([]string, len(t.Artists))
	for i, a := range t.Artists {
		names[i] = a.Name
	}
	return Track{Artist: strings.Join(names, ","), Album: t.Album.Name, Title: t.Name, URI: t.URI}
}

func (c *Client) readLikedSongsPage(ctx context.Context, pageURL, accessToken string) (likedSongsPage, error) {
	for waits := 0; ; waits++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
		if err != nil {
			return likedSongsPage{}, err
		}
		req.Header.Set("Authorization", "Bearer "+accessToken)
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return likedSongsPage{}, err
		}
		isRateLimited := resp.StatusCode == http.StatusTooManyRequests
		if isRateLimited && waits < mostRateLimitWaits {
			wait := retryAfter(resp)
			_ = resp.Body.Close()
			select {
			case <-ctx.Done():
				return likedSongsPage{}, ctx.Err()
			case <-time.After(wait):
			}
			continue
		}
		return decodeLikedSongsPage(resp)
	}
}

func decodeLikedSongsPage(resp *http.Response) (likedSongsPage, error) {
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return likedSongsPage{}, fmt.Errorf("spotify's liked songs answered %d", resp.StatusCode)
	}
	var page likedSongsPage
	err := json.NewDecoder(resp.Body).Decode(&page)
	return page, err
}

// retryAfter is a 429's Retry-After, kept between a second and a minute.
func retryAfter(resp *http.Response) time.Duration {
	seconds, err := strconv.Atoi(resp.Header.Get("Retry-After"))
	if err != nil {
		seconds = 5
	}
	return time.Duration(min(max(seconds, 1), 60)) * time.Second
}
