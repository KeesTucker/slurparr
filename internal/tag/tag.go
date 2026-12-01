// Package tag writes slurparr's tags into FLAC and MP3 files, replacing the
// uploader's, and reads back the MusicBrainz IDs Lidarr or slurparr wrote.
package tag

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ErrUnsupported is a file that isn't FLAC or MP3.
var ErrUnsupported = errors.New("only FLAC and MP3 are tagged")

// Tags is everything slurparr writes. Empty fields are left out.
type Tags struct {
	Title       string
	Artist      string   // the credit as printed: "Yung Kayo feat. Yeat"
	Artists     []string // each credited artist
	Album       string
	AlbumArtist string
	TrackNumber int
	TrackTotal  int
	DiscNumber  int
	DiscTotal   int
	Date        string // "2024-03-08", "2024"

	RecordingID    string // MUSICBRAINZ_TRACKID: Picard's name for the recording
	ReleaseTrackID string
	ReleaseID      string
	ReleaseGroupID string
	ArtistIDs      []string
	AlbumArtistIDs []string

	// Cover is a JPEG or PNG. Nil keeps the file's own pictures.
	Cover []byte
}

// IDs are the MusicBrainz IDs read back from a file, and the title and artist to look them up by when it has none.
type IDs struct {
	RecordingID string
	ReleaseID   string
	Title       string
	Artist      string
}

// HasMusicBrainzIDs says the file's recording and release are known.
func (ids IDs) HasMusicBrainzIDs() bool { return ids.RecordingID != "" && ids.ReleaseID != "" }

// Write replaces path's tags with t. It writes a copy beside the file and
// renames it over, so a crash never leaves half a file.
func Write(path string, t Tags) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var tagged []byte
	switch strings.ToLower(filepath.Ext(path)) {
	case ".flac":
		tagged, err = writeFLAC(data, t)
	case ".mp3":
		tagged, err = writeID3(data, t)
	default:
		return ErrUnsupported
	}
	if err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	tmp := path + ".slurparr-tmp"
	if err := os.WriteFile(tmp, tagged, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Read returns the MusicBrainz IDs in path's tags.
func Read(path string) (IDs, error) {
	data, err := readHead(path)
	if err != nil {
		return IDs{}, err
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".flac":
		return readFLAC(data)
	case ".mp3":
		return readID3(data)
	}
	return IDs{}, ErrUnsupported
}

// readHead reads enough of a file for its tags: the first 16 MB covers any
// FLAC metadata or ID3 tag short of a giant cover.
func readHead(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, 16<<20)
	n, err := f.Read(buf)
	if n == 0 && err != nil {
		return nil, err
	}
	return buf[:n], nil
}

// numberOf is "3/12", or "3" when the total isn't known.
func numberOf(n, total int) string {
	if total > 0 {
		return strconv.Itoa(n) + "/" + strconv.Itoa(total)
	}
	return strconv.Itoa(n)
}

func coverMIME(cover []byte) string {
	if len(cover) > 4 && string(cover[1:4]) == "PNG" {
		return "image/png"
	}
	return "image/jpeg"
}
