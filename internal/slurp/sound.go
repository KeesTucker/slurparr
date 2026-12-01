package slurp

import (
	"context"
	"fmt"
	"strings"

	"github.com/KeesTucker/slurparr/internal/acoustid"
	"github.com/KeesTucker/slurparr/internal/words"
)

// anotherSongAmong listens to each downloaded file and names the first that is really another song. A file AcoustID
// doesn't know, or that fpcalc can't read, is taken on its name.
func (s *Slurper) anotherSongAmong(ctx context.Context, job Job, arrived map[int]string) (string, bool) {
	if s.AcoustID == nil {
		return "", false
	}
	for i, local := range arrived {
		recordings, err := s.AcoustID.Identify(ctx, local)
		if err != nil {
			s.Log.Warn("checking a download's sound", "file", local, "err", err)
			continue
		}
		if other, isOther := soundsLikeAnotherSong(job.Tracks[i], recordings); isOther {
			return fmt.Sprintf("the file was really %s by %s", other.Title, strings.Join(other.Artists, ", ")), true
		}
	}
	return "", false
}

// soundsLikeAnotherSong says AcoustID knows the sound and none of what it sounds like is the wanted track. A
// recording counts as the track by its ID, or by sharing its title and an artist, since MusicBrainz often has the
// same song as several recordings and songs tagged from Spotify's names have no ID.
func soundsLikeAnotherSong(want WantedTrack, soundsLike []acoustid.Recording) (acoustid.Recording, bool) {
	if len(soundsLike) == 0 {
		return acoustid.Recording{}, false
	}
	wantedTitle := words.Set(withoutFeatures(want.Tags.Title))
	wantedArtists := words.Set(want.Tags.Artist + " " + want.artistToSearchFor())
	for _, r := range soundsLike {
		isSameRecording := want.Tags.RecordingID != "" && r.ID == want.Tags.RecordingID
		titleShare := words.ShareOfWordsIn(words.Split(withoutFeatures(r.Title)), wantedTitle)
		artistShare := words.ShareOfWordsIn(words.Split(strings.Join(r.Artists, " ")), wantedArtists)
		isSameSong := titleShare == 1 && artistShare > 0
		if isSameRecording || isSameSong {
			return acoustid.Recording{}, false
		}
	}
	return soundsLike[0], true
}
