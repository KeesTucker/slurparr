package musicbrainz

import "strings"

// Credit is one artist of an artist credit, with what joins it to the next
// ("feat.", " & ").
type Credit struct {
	Name       string `json:"name"`
	JoinPhrase string `json:"joinphrase"`
	Artist     struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"artist"`
}

// Credits is an artist credit as MusicBrainz writes it.
type Credits []Credit

// String is the credit as it's printed: "Yung Kayo feat. Yeat".
func (cs Credits) String() string {
	var b strings.Builder
	for _, c := range cs {
		b.WriteString(c.Name)
		b.WriteString(c.JoinPhrase)
	}
	return b.String()
}

// Names lists each credited artist on their own.
func (cs Credits) Names() []string {
	names := make([]string, 0, len(cs))
	for _, c := range cs {
		names = append(names, c.Artist.Name)
	}
	return names
}

// IDs lists each credited artist's MBID.
func (cs Credits) IDs() []string {
	ids := make([]string, 0, len(cs))
	for _, c := range cs {
		ids = append(ids, c.Artist.ID)
	}
	return ids
}

// ReleaseGroup is an album, EP or single, across all its editions.
type ReleaseGroup struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	PrimaryType    string   `json:"primary-type"`
	SecondaryTypes []string `json:"secondary-types"`
	FirstRelease   string   `json:"first-release-date"`
	Credits        Credits  `json:"artist-credit"`
	// ReleaseCount is how many editions it has: search results say.
	ReleaseCount int `json:"count"`
}

// Year is the first release's year, or "".
func (g ReleaseGroup) Year() string { return yearOf(g.FirstRelease) }

// Kind is "Album", "EP", "Single", or those with what else it is
// ("Album · Compilation").
func (g ReleaseGroup) Kind() string {
	return strings.Join(append([]string{g.PrimaryType}, g.SecondaryTypes...), " · ")
}

// Recording is one song, as it was recorded.
type Recording struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	LengthMs int       `json:"length"`
	Credits  Credits   `json:"artist-credit"`
	Releases []Release `json:"releases"`
}

// Release is one edition of a release group, with its tracks when asked for.
type Release struct {
	ID           string       `json:"id"`
	Title        string       `json:"title"`
	Status       string       `json:"status"`
	Date         string       `json:"date"`
	Country      string       `json:"country"`
	Credits      Credits      `json:"artist-credit"`
	ReleaseGroup ReleaseGroup `json:"release-group"`
	Media        []Medium     `json:"media"`
}

// Year is the release's year, falling back to its group's first release.
func (r Release) Year() string {
	if y := yearOf(r.Date); y != "" {
		return y
	}
	return r.ReleaseGroup.Year()
}

// TrackCount counts the tracks on every disc.
func (r Release) TrackCount() int {
	n := 0
	for _, m := range r.Media {
		n += m.TrackCount
	}
	return n
}

// Medium is one disc (or the one digital "disc").
type Medium struct {
	Position   int     `json:"position"`
	Format     string  `json:"format"`
	TrackCount int     `json:"track-count"`
	Tracks     []Track `json:"tracks"`
}

// Track is one track of a release.
type Track struct {
	ID        string  `json:"id"`
	Position  int     `json:"position"`
	Title     string  `json:"title"`
	LengthMs  int     `json:"length"`
	Credits   Credits `json:"artist-credit"`
	Recording struct {
		ID string `json:"id"`
	} `json:"recording"`
}

// Artist is someone (or a band) who makes music.
type Artist struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Disambiguation string `json:"disambiguation"`
	Country        string `json:"country"`
}

func yearOf(date string) string {
	if len(date) < 4 {
		return ""
	}
	return date[:4]
}
