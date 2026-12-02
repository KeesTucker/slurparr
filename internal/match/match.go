// Package match picks the Soulseek folder to download a song or album from.
// A candidate is one peer's folder; each wanted track gets the best file in
// it, judged by the words in its path, its length and its format.
package match

import (
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/KeesTucker/slurparr/internal/slskd"
	"github.com/KeesTucker/slurparr/internal/words"
)

// Want is a track to find.
type Want struct {
	Artist        string
	Title         string
	Album         string
	Number        int
	LengthSeconds int
}

// Candidate is one peer's folder, with the file it offers for each wanted
// track (by index into the wants; a missing key is a track it lacks).
type Candidate struct {
	Username  string
	Directory string
	Files     map[int]slskd.File
	// Score orders candidates, higher first. IsSure says it can be taken
	// without asking: every track found, the words and lengths agree.
	Score  float64
	IsSure bool
	Format string
	Peer   Peer
}

// Peer is how quickly a peer is likely to send.
type Peer struct {
	HasFreeUploadSlot bool
	QueueLength       int
	UploadSpeed       int
}

// Key names the folder across searches, so a failed one isn't picked again.
func (c Candidate) Key() string { return c.Username + "|" + c.Directory }

// unwantedVersions are words that mark a different version of a song, unless
// the wanted title has them too.
var unwantedVersions = []string{"remix", "sped", "slowed", "nightcore", "live", "instrumental", "acapella", "cappella", "karaoke", "cover", "reverb", "8d", "edit", "mix", "bootleg", "flip", "vip", "rework", "demo"}

// Rank turns search responses into candidates, best first, leaving out
// folders a candidate key in skip names and folders with none of the tracks.
func Rank(wants []Want, responses []slskd.Response, skip map[string]bool) []Candidate {
	var candidates []Candidate
	for _, r := range responses {
		byDirectory := map[string][]slskd.File{}
		for _, f := range r.Files {
			byDirectory[f.Directory()] = append(byDirectory[f.Directory()], f)
		}
		peer := Peer{r.HasFreeUploadSlot, r.QueueLength, r.UploadSpeed}
		for dir, files := range byDirectory {
			c, ok := judgeFolder(wants, files, peer)
			c.Username, c.Directory = r.Username, dir
			if ok && !skip[c.Key()] {
				candidates = append(candidates, c)
			}
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].Score > candidates[j].Score })
	return candidates
}

type fileMatch struct {
	file   slskd.File
	score  float64
	isSure bool
}

func judgeFolder(wants []Want, files []slskd.File, peer Peer) (Candidate, bool) {
	c := Candidate{Files: map[int]slskd.File{}, Peer: peer}
	used := map[string]bool{}
	var total float64
	allSure := true
	for i, w := range wants {
		best, found := bestFile(w, files, used, len(wants) > 1)
		if !found {
			allSure = false
			continue
		}
		used[best.file.Filename] = true
		c.Files[i] = best.file
		total += best.score
		allSure = allSure && best.isSure
	}
	if len(c.Files) == 0 {
		return c, false
	}
	shareFound := float64(len(c.Files)) / float64(len(wants))
	averageMatch := total / float64(len(c.Files))
	c.Format = folderFormat(c.Files)
	c.Score = shareFound*3 + averageMatch + peerScore(peer)
	c.IsSure = allSure && len(c.Files) == len(wants)
	return c, true
}

// bestFile finds the file in a folder that is the wanted track. In an album
// folder the track number counts as well as the title.
func bestFile(w Want, files []slskd.File, used map[string]bool, isAlbum bool) (fileMatch, bool) {
	titleWords := words.Split(w.Title)
	artistWords := words.Split(w.Artist)
	titleSet := words.Set(w.Title)
	wantedWords := words.Set(w.Title + " " + w.Artist + " " + w.Album)
	var best fileMatch
	found := false
	for _, f := range files {
		formatScore, isWantedFormat := formatScore(f)
		if used[f.Filename] || f.IsLocked || !isWantedFormat {
			continue
		}
		nameSet := words.Set(stripExtension(f.Name()))
		pathSet := words.Set(f.Filename)
		titleShare := words.ShareOfWordsIn(titleWords, nameSet)
		artistShare := words.ShareOfWordsIn(artistWords, pathSet)
		if titleShare < 0.5 || hasUnwantedVersion(nameSet, titleSet) || hasCensoredVersion(pathSet, wantedWords) {
			continue
		}
		lengthScore, isLengthOK, isLengthKnown := lengthScore(w.LengthSeconds, f.LengthSeconds)
		if !isLengthOK {
			continue
		}
		isNumberRight := isAlbum && hasTrackNumber(f.Name(), w.Number)
		score := titleShare*2 + artistShare + lengthScore + formatScore
		if isNumberRight {
			score += 0.5
		}
		// Without a length to check, the whole artist has to be in the path.
		isSure := titleShare == 1 && (artistShare >= 0.5 && isLengthKnown || artistShare == 1)
		if !found || score > best.score {
			best, found = fileMatch{f, score, isSure}, true
		}
	}
	return best, found
}

// censoredVersions mark a clean copy. A clean album is often only marked on its folder ("Album (Clean)/03 - Song"),
// and runs the same length, so these are looked for in the whole path. The rest of unwantedVersions aren't: a
// "Remixes" or "Live" folder can hold the real song.
var censoredVersions = []string{"clean", "censored", "radio"}

// hasCensoredVersion says the path marks a clean copy, unless the wanted song's own words (its title, artist or
// album: "Not for Radio", "Radio Moscow") have the word.
func hasCensoredVersion(path, wantedWords map[string]bool) bool {
	for _, v := range censoredVersions {
		if path[v] && !wantedWords[v] {
			return true
		}
	}
	return false
}

func hasUnwantedVersion(name, wantedTitle map[string]bool) bool {
	for _, v := range unwantedVersions {
		if name[v] && !wantedTitle[v] {
			return true
		}
	}
	return false
}

// lengthScore is 1 for a length within 3s, falling to 0 at 10s, past which
// the file is the wrong one. An unknown length scores half and is let through.
func lengthScore(wantSeconds, haveSeconds int) (score float64, ok, isKnown bool) {
	if wantSeconds == 0 || haveSeconds == 0 {
		return 0.5, true, false
	}
	off := math.Abs(float64(wantSeconds - haveSeconds))
	switch {
	case off <= 3:
		return 1, true, true
	case off <= 10:
		return 1 - (off-3)/7, true, true
	default:
		return 0, false, true
	}
}

// formatScore prefers FLAC, then 320 MP3. An MP3 under 192 kbps is taken last, as some songs only exist as an
// uploader's poor rip and Kees would rather have that than nothing; it scores below a 192 by more than a peer's
// score swings, so a busy peer's good copy still wins. Other formats aren't taken: the tagger only writes FLAC and
// MP3.
func formatScore(f slskd.File) (float64, bool) {
	switch f.Extension() {
	case "flac":
		return 1, true
	case "mp3":
		switch {
		case f.BitRate >= 320:
			return 0.9, true
		case f.BitRate >= 256:
			return 0.7, true
		case f.BitRate == 0:
			return 0.5, true
		case f.BitRate >= 192:
			return 0.4, true
		default:
			return -1.2, true
		}
	}
	return 0, false
}

func peerScore(p Peer) float64 {
	score := math.Min(float64(p.UploadSpeed)/(5<<20), 1) * 0.5
	if p.HasFreeUploadSlot {
		score += 0.5
	}
	return score - math.Min(float64(p.QueueLength)/50, 0.5)
}

func folderFormat(files map[int]slskd.File) string {
	formats := map[string]bool{}
	for _, f := range files {
		label := strings.ToUpper(f.Extension())
		if f.Extension() == "mp3" && f.BitRate > 0 {
			label = "MP3 " + strconv.Itoa(f.BitRate)
		}
		formats[label] = true
	}
	labels := make([]string, 0, len(formats))
	for l := range formats {
		labels = append(labels, l)
	}
	sort.Strings(labels)
	return strings.Join(labels, ", ")
}

// hasTrackNumber says a filename starts with the track number ("03 - ...",
// "3. ...", "1-03 ...").
func hasTrackNumber(name string, number int) bool {
	digits := strings.TrimLeft(name, " ")
	if i := strings.IndexAny(digits, "-."); i > 0 && i <= 2 && len(digits) > i+2 && isDigit(digits[i+1]) {
		digits = digits[i+1:]
	}
	end := 0
	for end < len(digits) && isDigit(digits[end]) {
		end++
	}
	return end > 0 && end <= 3 && mustAtoi(digits[:end]) == number
}

func stripExtension(name string) string {
	if i := strings.LastIndex(name, "."); i > 0 {
		return name[:i]
	}
	return name
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

func mustAtoi(digits string) int {
	n, _ := strconv.Atoi(digits)
	return n
}
