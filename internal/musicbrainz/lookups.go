package musicbrainz

import (
	"context"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/KeesTucker/slurparr/internal/spotify"
	"github.com/KeesTucker/slurparr/internal/words"
)

// SearchRecordings finds songs for a free-text query.
func (c *Client) SearchRecordings(ctx context.Context, query string, limit int) ([]Recording, error) {
	var body struct {
		Recordings []Recording `json:"recordings"`
	}
	q := url.Values{"query": {query}, "limit": {strconv.Itoa(limit)}}
	err := c.get(ctx, "/ws/2/recording", q, &body)
	return body.Recordings, err
}

// FindRecording looks a song up by its artist and title, as Spotify or a
// playlist names it, and returns the best match, or ErrNotFound. Of several
// recordings with the name, the one on the most releases is the original.
func (c *Client) FindRecording(ctx context.Context, artist, title string) (Recording, error) {
	spotifyName := readSpotifyTitle(title)
	query := `recording:"` + luceneEscape(spotifyName.searchedFor) + `" AND artist:"` + luceneEscape(firstArtist(artist)) + `"`
	found, err := c.SearchRecordings(ctx, query, 25)
	if err != nil {
		return Recording{}, err
	}
	var best Recording
	for _, r := range found {
		isSameTitle := spotifyName.isNamedBy(r.Title)
		isSameArtist := strings.Contains(words.Normalise(r.Credits.String()), words.Normalise(firstArtist(artist)))
		if isSameTitle && isSameArtist && (best.ID == "" || len(r.Releases) > len(best.Releases)) {
			best = r
		}
	}
	if best.ID == "" {
		return Recording{}, ErrNotFound
	}
	return best, nil
}

// SearchSongs finds songs for what someone typed, like "charli xcx 360".
// MusicBrainz ranks remixes and mashups that repeat the words above the
// song, so results are re-ranked: the title and artist together covering
// every word first, titles with extra words after, then by how many releases
// a recording is on. Copies of the same song are dropped.
func (c *Client) SearchSongs(ctx context.Context, typed string) ([]Recording, error) {
	escaped := luceneEscape(typed)
	found, err := c.SearchRecordings(ctx, "recording:("+escaped+") AND artist:("+escaped+")", 50)
	if err == nil && len(found) == 0 {
		found, err = c.SearchRecordings(ctx, escaped, 25)
	}
	if err != nil {
		return nil, err
	}
	typedWords := words.Set(typed)
	rank := func(r Recording) searchRank {
		return rankByWords(typedWords, r.Title, r.Credits.String(), len(r.Releases))
	}
	sort.SliceStable(found, func(i, j int) bool { return rank(found[i]).isBetterThan(rank(found[j])) })
	seen := map[string]bool{}
	var songs []Recording
	for _, r := range found {
		key := words.Normalise(r.Title) + "|" + words.Normalise(r.Credits.String())
		if !seen[key] {
			seen[key] = true
			songs = append(songs, r)
		}
	}
	return songs[:min(len(songs), 20)], nil
}

// SearchAlbums finds albums, EPs and singles for what someone typed, ranked
// the same way as SearchSongs.
func (c *Client) SearchAlbums(ctx context.Context, typed string) ([]ReleaseGroup, error) {
	escaped := luceneEscape(typed)
	found, err := c.SearchReleaseGroups(ctx, "releasegroup:("+escaped+") AND artist:("+escaped+")", 50)
	if err == nil && len(found) == 0 {
		found, err = c.SearchReleaseGroups(ctx, escaped, 25)
	}
	if err != nil {
		return nil, err
	}
	typedWords := words.Set(typed)
	rank := func(g ReleaseGroup) searchRank {
		return rankByWords(typedWords, g.Title, g.Credits.String(), g.ReleaseCount)
	}
	sort.SliceStable(found, func(i, j int) bool { return rank(found[i]).isBetterThan(rank(found[j])) })
	return found[:min(len(found), 20)], nil
}

type searchRank struct {
	coversEverything, hasNoExtraWords bool
	releases                          int
}

func (a searchRank) isBetterThan(b searchRank) bool {
	if a.coversEverything != b.coversEverything {
		return a.coversEverything
	}
	if a.hasNoExtraWords != b.hasNoExtraWords {
		return a.hasNoExtraWords
	}
	return a.releases > b.releases
}

func rankByWords(typed map[string]bool, title, artist string, releases int) searchRank {
	titleWords, artistWords := words.Set(title), words.Set(artist)
	coversEverything := true
	for w := range typed {
		coversEverything = coversEverything && (titleWords[w] || artistWords[w])
	}
	hasNoExtraWords := true
	for w := range titleWords {
		hasNoExtraWords = hasNoExtraWords && typed[w]
	}
	return searchRank{coversEverything, hasNoExtraWords, releases}
}

// SearchReleaseGroups finds albums, EPs and singles for a free-text query.
func (c *Client) SearchReleaseGroups(ctx context.Context, query string, limit int) ([]ReleaseGroup, error) {
	var body struct {
		ReleaseGroups []ReleaseGroup `json:"release-groups"`
	}
	q := url.Values{"query": {query}, "limit": {strconv.Itoa(limit)}}
	err := c.get(ctx, "/ws/2/release-group", q, &body)
	return body.ReleaseGroups, err
}

// SearchArtists finds artists for a free-text query.
func (c *Client) SearchArtists(ctx context.Context, query string, limit int) ([]Artist, error) {
	var body struct {
		Artists []Artist `json:"artists"`
	}
	q := url.Values{"query": {query}, "limit": {strconv.Itoa(limit)}}
	err := c.get(ctx, "/ws/2/artist", q, &body)
	return body.Artists, err
}

// ArtistReleaseGroups lists an artist's albums, EPs and singles, newest first.
func (c *Client) ArtistReleaseGroups(ctx context.Context, artistID string) ([]ReleaseGroup, error) {
	var body struct {
		ReleaseGroups []ReleaseGroup `json:"release-groups"`
	}
	q := url.Values{"artist": {artistID}, "type": {"album|ep|single"}, "limit": {"100"}, "inc": {"artist-credits"}}
	if err := c.get(ctx, "/ws/2/release-group", q, &body); err != nil {
		return nil, err
	}
	groups := body.ReleaseGroups
	sort.SliceStable(groups, func(i, j int) bool { return groups[i].FirstRelease > groups[j].FirstRelease })
	return groups, nil
}

// Release reads one release with its tracks, credits and group.
func (c *Client) Release(ctx context.Context, releaseID string) (Release, error) {
	var r Release
	q := url.Values{"inc": {"recordings artist-credits release-groups media"}}
	err := c.get(ctx, "/ws/2/release/"+url.PathEscape(releaseID), q, &r)
	return r, err
}

// ReleaseOfGroup picks the edition of a release group to download: an
// official one, the earliest, digital before physical on the same day.
func (c *Client) ReleaseOfGroup(ctx context.Context, groupID string) (Release, error) {
	var body struct {
		Releases []Release `json:"releases"`
	}
	q := url.Values{"release-group": {groupID}, "inc": {"media"}, "limit": {"100"}}
	if err := c.get(ctx, "/ws/2/release", q, &body); err != nil {
		return Release{}, err
	}
	if len(body.Releases) == 0 {
		return Release{}, ErrNotFound
	}
	best := pickRelease(body.Releases)
	return c.Release(ctx, best.ID)
}

// ReleaseOfRecording picks the release a song is filed under: its first
// official album, else EP, else single, before any compilation or live album.
func (c *Client) ReleaseOfRecording(ctx context.Context, recordingID string) (Release, error) {
	var rec Recording
	q := url.Values{"inc": {"releases release-groups media"}}
	if err := c.get(ctx, "/ws/2/recording/"+url.PathEscape(recordingID), q, &rec); err != nil {
		return Release{}, err
	}
	if len(rec.Releases) == 0 {
		return Release{}, ErrNotFound
	}
	best := pickRelease(rec.Releases)
	return c.Release(ctx, best.ID)
}

var primaryRank = map[string]int{"Album": 0, "EP": 1, "Single": 2}

func pickRelease(releases []Release) Release {
	rank := func(r Release) []int {
		// A compilation goes last of all: it files the song under Various Artists, and Soulseek is full of other
		// songs on other compilations with the same name.
		isCompilation := slices.Contains(r.ReleaseGroup.SecondaryTypes, "Compilation")
		isOfficial := r.Status == "Official"
		isStudio := len(r.ReleaseGroup.SecondaryTypes) == 0
		primary, isKnownType := primaryRank[r.ReleaseGroup.PrimaryType]
		if !isKnownType {
			primary = 3
		}
		isDigital := len(r.Media) > 0 && r.Media[0].Format == "Digital Media"
		return []int{boolRank(!isCompilation), boolRank(isOfficial), boolRank(isStudio), primary, boolRank(r.Date != ""), dateRank(r.Date), boolRank(isDigital)}
	}
	sorted := append([]Release(nil), releases...)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := rank(sorted[i]), rank(sorted[j])
		for k := range a {
			if a[k] != b[k] {
				return a[k] < b[k]
			}
		}
		return false
	})
	return sorted[0]
}

func boolRank(b bool) int {
	if b {
		return 0
	}
	return 1
}

// dateRank orders "2019", "2019-03" and "2019-03-08" by when they start.
func dateRank(date string) int {
	digits := strings.ReplaceAll(date, "-", "")
	for len(digits) < 8 {
		digits += "0"
	}
	n, _ := strconv.Atoi(digits)
	return n
}

// TrackOf finds a recording's track on a release.
func TrackOf(r Release, recordingID string) (Medium, Track, bool) {
	for _, m := range r.Media {
		for _, t := range m.Tracks {
			if t.Recording.ID == recordingID {
				return m, t, true
			}
		}
	}
	return Medium{}, Track{}, false
}

// spotifyTitle is a Spotify title and the MusicBrainz titles it matches. Spotify puts features and versions in the
// title ("Aries (feat. Peter Hook and Georgia)", "Déjà Vu - Live from NW10"), where MusicBrainz credits features as
// artists and puts versions in brackets ("Déjà vu (live from NW10)").
type spotifyTitle struct {
	// searchedFor is the title before any version, without features.
	searchedFor string
	matches     map[string]bool
}

func readSpotifyTitle(title string) spotifyTitle {
	withoutFeatures := spotify.WithoutFeatures(title)
	base, _, _ := strings.Cut(withoutFeatures, " - ")
	if strings.TrimSpace(base) == "" {
		base = withoutFeatures
	}
	// PlainTitle drops only edition notes: a remaster is the same recording, a live take or a remix its own.
	matches := map[string]bool{
		words.Normalise(title):                     true,
		words.Normalise(withoutFeatures):           true,
		words.Normalise(spotify.PlainTitle(title)): true,
	}
	return spotifyTitle{searchedFor: base, matches: matches}
}

func (t spotifyTitle) isNamedBy(musicBrainzTitle string) bool {
	return t.matches[words.Normalise(musicBrainzTitle)]
}

// firstArtist is the main artist of Spotify's artist string, without the ones it joined on.
func firstArtist(artist string) string {
	return spotify.MainArtist(artist)
}

func luceneEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
}
