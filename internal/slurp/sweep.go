package slurp

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"time"
)

// downloadsSubfolder holds a folder per download try, under the downloads folder.
const downloadsSubfolder = "slurparr"

const (
	// sweepEvery spaces the sweeps of the downloads folder.
	sweepEvery = 10 * time.Minute
	// sweptAfter leaves a folder alone this long after it last changed, in
	// case its job's download is still being saved.
	sweptAfter = 10 * time.Minute
)

// sweepDownloads deletes the download folders no active job is waiting on: a
// done, failed or removed job's, and a dropped try's. Syncthing's downloads
// folder is receive only, so a Revert Local Changes there brings back
// everything slurparr filed; the next sweep takes it away again.
func (s *Slurper) sweepDownloads() {
	root := filepath.Join(s.Config.DownloadsDir, downloadsSubfolder)
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		s.Log.Warn("reading the downloads to sweep", "err", err)
		return
	}
	inUse := s.foldersInUse()
	now := s.Now()
	for _, entry := range entries {
		folder := path.Join(downloadsSubfolder, entry.Name())
		if !entry.IsDir() || inUse[folder] {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		hasSettled := now.Sub(info.ModTime()) > sweptAfter
		if !hasSettled {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, entry.Name())); err != nil {
			s.Log.Warn("sweeping a download", "folder", folder, "err", err)
			continue
		}
		s.Log.Info("swept a download no job needs", "folder", folder)
	}
}

// foldersInUse are the download folders active jobs are waiting on.
func (s *Slurper) foldersInUse() map[string]bool {
	inUse := map[string]bool{}
	for _, job := range s.Store.Get().Jobs {
		isWaitingOnItsFolder := job.Stage.IsActive() && job.Download != nil
		if isWaitingOnItsFolder {
			inUse[job.Download.Folder] = true
		}
	}
	return inUse
}
