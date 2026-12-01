package spotify

import (
	"regexp"
	"strings"
)

// featureCredit is a bracketed feature in a title: "(feat. Georgia)", "[with Drake]", "(Ft. Sad Night Dynamite)".
var featureCredit = regexp.MustCompile(`(?i)\s*[(\[](feat\.?|ft\.?|featuring|with)\s[^)\]]*[)\]]`)

// WithoutFeatures is title without its bracketed features. MusicBrainz and most uploaders credit features as
// artists, not in the title.
func WithoutFeatures(title string) string {
	return strings.TrimSpace(featureCredit.ReplaceAllString(title, ""))
}

// editionNotes start the " - …" notes Spotify adds that name an edition of the same recording, not another one.
// A remix, live take or piano version is its own recording, so those notes stay.
var editionNotes = []string{"remaster", "single version", "album version", "original mix", "explicit", "bonus track", "from "}

// PlainTitle is title as a release names the song: without features, and without a " - …" note that only names an
// edition. "Bullet - Single Version" is "Bullet", "Watergun - Dance Yourself Clean Remix" stays as it is.
func PlainTitle(title string) string {
	plain := WithoutFeatures(title)
	base, note, hasNote := strings.Cut(plain, " - ")
	if !hasNote || strings.TrimSpace(base) == "" {
		return plain
	}
	lowerNote := strings.ToLower(note)
	for _, edition := range editionNotes {
		isEditionNote := strings.HasPrefix(lowerNote, edition) || strings.Contains(lowerNote, "remaster")
		if isEditionNote {
			return strings.TrimSpace(base)
		}
	}
	return plain
}

// artistJoins split one artist string that is really several, past the first comma Spotify uses.
var artistJoins = []string{",", " feat. ", " feat ", " ft. ", " featuring ", " & ", " x ", " X ", " vs. ", " vs ", " with "}

// MainArtist is the first artist in Spotify's artist string. Spotify joins several with commas, but some arrive as
// one name: "Magic Whatever feat. Lauren Sanderson", "Oliver Tree & Little Big", "MIYAVI vs NVDES". Cutting a band
// like "Royal & the Serpent" to "Royal" only loosens a search by name, which the title still pins down.
func MainArtist(artist string) string {
	main := artist
	for _, join := range artistJoins {
		if before, _, found := strings.Cut(main, join); found && strings.TrimSpace(before) != "" {
			main = before
		}
	}
	return strings.TrimSpace(main)
}
