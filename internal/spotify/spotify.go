// Package spotify reads liked songs from Spotify's account data export.
package spotify

import (
	"encoding/json"
	"errors"
	"io"
)

// Track is one liked song as Spotify names it. URI is "spotify:track:...".
type Track struct {
	Artist string `json:"artist"`
	Album  string `json:"album"`
	Title  string `json:"track"`
	URI    string `json:"uri"`
}

// LikedSongs reads YourLibrary.json's "tracks", which are the liked songs.
func LikedSongs(r io.Reader) ([]Track, error) {
	var library struct {
		Tracks []Track `json:"tracks"`
	}
	if err := json.NewDecoder(r).Decode(&library); err != nil {
		return nil, err
	}
	if len(library.Tracks) == 0 {
		return nil, errors.New("no liked songs in it: is it YourLibrary.json?")
	}
	return library.Tracks, nil
}
