// Package words compares song, album and artist names the way people write
// them on Soulseek: any case, accents dropped, punctuation all over the place.
package words

import (
	"strings"
	"unicode"
)

// accents maps the accented letters music names use to plain ones.
var accents = strings.NewReplacer(
	"á", "a", "à", "a", "â", "a", "ä", "a", "ã", "a", "å", "a", "æ", "ae",
	"ç", "c", "é", "e", "è", "e", "ê", "e", "ë", "e",
	"í", "i", "ì", "i", "î", "i", "ï", "i", "ñ", "n",
	"ó", "o", "ò", "o", "ô", "o", "ö", "o", "õ", "o", "ø", "o", "œ", "oe",
	"ú", "u", "ù", "u", "û", "u", "ü", "u", "ý", "y", "ÿ", "y", "ß", "ss",
	"$", "s", "&", " and ", "‐", "-", "’", "'",
)

// Split lowercases s, drops accents and punctuation, and splits it into words.
// "Savage Ga$p" is ["savage", "gasp"], "Rollëd in" is ["rolled", "in"].
func Split(s string) []string {
	s = accents.Replace(strings.ToLower(s))
	s = strings.ReplaceAll(s, "'", "")
	return strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// Normalise is s as Split's words joined by spaces, for comparing names.
func Normalise(s string) string { return strings.Join(Split(s), " ") }

// ShareOfWordsIn is how many of want's words are in have, from 0 to 1.
func ShareOfWordsIn(want []string, have map[string]bool) float64 {
	if len(want) == 0 {
		return 1
	}
	found := 0
	for _, w := range want {
		if have[w] {
			found++
		}
	}
	return float64(found) / float64(len(want))
}

// Set is s's words as a set.
func Set(s string) map[string]bool {
	set := map[string]bool{}
	for _, w := range Split(s) {
		set[w] = true
	}
	return set
}
