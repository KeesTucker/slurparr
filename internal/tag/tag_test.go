package tag

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

var testTags = Tags{
	Title: "YEET (feat. Yeat)", Artist: "Yung Kayo feat. Yeat", Artists: []string{"Yung Kayo", "Yeat"},
	Album: "DFTK", AlbumArtist: "Yung Kayo", TrackNumber: 3, TrackTotal: 14, DiscNumber: 1, DiscTotal: 1,
	Date: "2022-02-04", RecordingID: "rec-id", ReleaseTrackID: "track-id", ReleaseID: "release-id",
	ReleaseGroupID: "group-id", ArtistIDs: []string{"a1", "a2"}, AlbumArtistIDs: []string{"a1"},
	Cover: []byte("\xff\xd8\xff\xe0fake jpeg"),
}

// makeAudio makes a second of silence with ffmpeg, tagged the way an
// uploader might have, or skips the test without ffmpeg.
func makeAudio(t *testing.T, ext string) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	path := filepath.Join(t.TempDir(), "in."+ext)
	cmd := exec.CommandContext(t.Context(), "ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "anullsrc=r=44100:cl=stereo", "-t", "1",
		"-metadata", "title=uploader's title", "-metadata", "comment=ripped by someone", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v: %s", err, out)
	}
	return path
}

func probeTags(t *testing.T, path string) map[string]string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "ffprobe", "-loglevel", "error", "-show_entries", "format_tags:format=duration", "-of", "json", path).Output()
	if err != nil {
		t.Fatalf("ffprobe can't read the tagged file: %v", err)
	}
	var probe struct {
		Format struct {
			Duration string            `json:"duration"`
			Tags     map[string]string `json:"tags"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &probe); err != nil {
		t.Fatal(err)
	}
	if probe.Format.Duration == "" {
		t.Fatal("the audio is gone")
	}
	return probe.Format.Tags
}

func TestWriteThenReadFLAC(t *testing.T) {
	path := makeAudio(t, "flac")
	if err := Write(path, testTags); err != nil {
		t.Fatal(err)
	}
	tags := probeTags(t, path)
	for key, want := range map[string]string{"TITLE": "YEET (feat. Yeat)", "ALBUM": "DFTK", "track": "3", "MUSICBRAINZ_ALBUMID": "release-id"} {
		if tags[key] != want {
			t.Errorf("%s = %q, want %q (all: %v)", key, tags[key], want, tags)
		}
	}
	if _, hasComment := tags["comment"]; hasComment {
		t.Error("the uploader's comment is still there")
	}
	ids, err := Read(path)
	if err != nil || ids != (IDs{RecordingID: "rec-id", ReleaseID: "release-id", Title: "YEET (feat. Yeat)", Artist: "Yung Kayo feat. Yeat"}) {
		t.Errorf("Read = %+v, %v", ids, err)
	}
}

func TestWriteThenReadMP3(t *testing.T) {
	path := makeAudio(t, "mp3")
	if err := Write(path, testTags); err != nil {
		t.Fatal(err)
	}
	tags := probeTags(t, path)
	for key, want := range map[string]string{"title": "YEET (feat. Yeat)", "album": "DFTK", "track": "3/14", "MusicBrainz Album Id": "release-id"} {
		if tags[key] != want {
			t.Errorf("%s = %q, want %q (all: %v)", key, tags[key], want, tags)
		}
	}
	ids, err := Read(path)
	if err != nil || ids != (IDs{RecordingID: "rec-id", ReleaseID: "release-id", Title: "YEET (feat. Yeat)", Artist: "Yung Kayo feat. Yeat"}) {
		t.Errorf("Read = %+v, %v", ids, err)
	}
}

func TestRewriteKeepsCoverWhenNoneGiven(t *testing.T) {
	for _, ext := range []string{"flac", "mp3"} {
		path := makeAudio(t, ext)
		if err := Write(path, testTags); err != nil {
			t.Fatal(err)
		}
		withoutCover := testTags
		withoutCover.Cover = nil
		withoutCover.Title = "second pass"
		if err := Write(path, withoutCover); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(path)
		if !containsBytes(data, []byte("fake jpeg")) {
			t.Errorf("%s: the cover went", ext)
		}
	}
}

// TestReadsTheNamesOfFilesTaggedElsewhere reads an uploader's title, so adopt can look the file up.
func TestReadsTheNamesOfFilesTaggedElsewhere(t *testing.T) {
	for _, ext := range []string{"flac", "mp3"} {
		ids, err := Read(makeAudio(t, ext))
		if err != nil || ids.Title != "uploader's title" || ids.HasMusicBrainzIDs() {
			t.Errorf("%s: %+v, %v", ext, ids, err)
		}
	}
}

func TestTextFramesKeepTheirAccents(t *testing.T) {
	for name, body := range map[string][]byte{
		"latin-1":  {0, 'D', 0xe9, 'j', 0xe0, ' ', 'V', 'u'},
		"utf-16":   append([]byte{1, 0xff, 0xfe}, 'D', 0, 0xe9, 0, 'j', 0, 0xe0, 0, ' ', 0, 'V', 0, 'u', 0),
		"utf-16be": {2, 0, 'D', 0, 0xe9, 0, 'j', 0, 0xe0, 0, ' ', 0, 'V', 0, 'u'},
		"utf-8":    append([]byte{3}, "Déjà Vu\x00"...),
	} {
		if got := textFrame(body); got != "Déjà Vu" {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestUTF16UserText(t *testing.T) {
	body := append([]byte{1, 0xff, 0xfe}, utf16le("MusicBrainz Album Id\x00release-id")...)
	desc, value, ok := userTextFrame(body)
	if !ok || desc != "MusicBrainz Album Id" || value != "release-id" {
		t.Errorf("got %q %q %v", desc, value, ok)
	}
}

func utf16le(s string) []byte {
	var b []byte
	for _, r := range s {
		b = append(b, byte(r), 0)
	}
	return b
}

func containsBytes(haystack, needle []byte) bool {
	return bytes.Contains(haystack, needle)
}
