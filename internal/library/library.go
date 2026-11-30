// Package library files tagged songs into the music folder and keeps track of
// which recordings it already has.
package library

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/KeesTucker/slurparr/internal/tag"
)

// Library is the music folder. Its index maps recording MBIDs to files.
type Library struct {
	Root string

	mu    sync.Mutex
	index map[string]string
}

func New(root string) *Library { return &Library{Root: root, index: map[string]string{}} }

// RelativePath is where a song goes, the way Lidarr laid the library out:
// "Artist/Album (2024)/03 - Title.flac", "01-03 - Title" past one disc.
func RelativePath(artistFolder string, t tag.Tags, ext string) string {
	albumFolder := cleanName(t.Album)
	if year := yearOf(t.Date); year != "" {
		albumFolder += " (" + year + ")"
	}
	name := cleanName(t.Title)
	switch {
	case t.DiscTotal > 1:
		name = fmt.Sprintf("%02d-%02d - %s", t.DiscNumber, t.TrackNumber, name)
	case t.TrackNumber > 0:
		name = fmt.Sprintf("%02d - %s", t.TrackNumber, name)
	}
	return filepath.Join(cleanName(artistFolder), albumFolder, name+"."+strings.TrimPrefix(ext, "."))
}

// Add moves a tagged file into the library at rel and indexes it. A file
// already there is replaced. It returns the new full path.
func (l *Library) Add(from, rel, recordingID string) (string, error) {
	to := filepath.Join(l.Root, rel)
	if err := os.MkdirAll(filepath.Dir(to), 0o775); err != nil {
		return "", err
	}
	if err := move(from, to); err != nil {
		return "", err
	}
	if recordingID != "" {
		l.mu.Lock()
		l.index[recordingID] = to
		l.mu.Unlock()
	}
	return to, nil
}

// Has says where the library keeps a recording, if it does.
func (l *Library) Has(recordingID string) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	path, ok := l.index[recordingID]
	return path, ok
}

// Index reads every file's recording ID. Files without one go to untagged.
func (l *Library) Index() (untagged []string, err error) {
	index := map[string]string{}
	err = filepath.WalkDir(l.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		ids, err := tag.Read(path)
		if errors.Is(err, tag.ErrUnsupported) {
			return nil
		}
		if err != nil || ids.RecordingID == "" {
			untagged = append(untagged, path)
			return nil
		}
		index[ids.RecordingID] = path
		return nil
	})
	l.mu.Lock()
	l.index = index
	l.mu.Unlock()
	return untagged, err
}

// RemoveEmptyFolders deletes folders a move left empty, up to the root.
func (l *Library) RemoveEmptyFolders(dir string) {
	for dir != l.Root && strings.HasPrefix(dir, l.Root) {
		if os.Remove(dir) != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

// move renames, or copies then deletes when from is on another filesystem.
func move(from, to string) error {
	err := os.Rename(from, to)
	if !errors.Is(err, syscall.EXDEV) {
		return err
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	tmp := to + ".slurparr-tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, to); err != nil {
		return err
	}
	return os.Remove(from)
}

// illegal are the characters Windows and Samba can't take in a name.
var illegal = strings.NewReplacer(": ", " - ", ":", "-", "/", "+", `\`, "+", "?", "", "*", "", `"`, "'", "<", "", ">", "", "|", "")

func cleanName(s string) string {
	s = strings.TrimSpace(illegal.Replace(s))
	s = strings.TrimRight(s, ". ")
	if s == "" {
		return "Unknown"
	}
	return s
}

func yearOf(date string) string {
	if len(date) < 4 {
		return ""
	}
	return date[:4]
}
