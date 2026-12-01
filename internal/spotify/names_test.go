package spotify

import "testing"

func TestPlainTitleDropsOnlyEditionNotes(t *testing.T) {
	for title, want := range map[string]string{
		"Bullet - Single Version":                                     "Bullet",
		"A Sparrow's Song - Remastered 2021":                          "A Sparrow's Song",
		"Feel Good Inc. - 2005 Remaster":                              "Feel Good Inc.",
		"Enemy (with JID) - from the series Arcane League of Legends": "Enemy",
		"Record Player (with AJR)":                                    "Record Player",
		"Demon (Ft. Sad Night Dynamite)":                              "Demon",
		"Watergun - Dance Yourself Clean Remix":                       "Watergun - Dance Yourself Clean Remix",
		"Déjà Vu (feat. Alicai Harley) - Live from NW10":              "Déjà Vu - Live from NW10",
		"Change It All - Piano":                                       "Change It All - Piano",
		"Killshot":                                                    "Killshot",
	} {
		if got := PlainTitle(title); got != want {
			t.Errorf("%s: %q, want %q", title, got, want)
		}
	}
}

func TestMainArtistSplitsArtistsSpotifyJoined(t *testing.T) {
	for artist, want := range map[string]string{
		"Magic Whatever feat. Lauren Sanderson": "Magic Whatever",
		"Oliver Tree & Little Big":              "Oliver Tree",
		"MIYAVI vs NVDES vs Seann Bowe":         "MIYAVI",
		"HVDES x sharks!":                       "HVDES",
		"Gorillaz,Alicai Harley":                "Gorillaz",
		"Sad Night Dynamite":                    "Sad Night Dynamite",
	} {
		if got := MainArtist(artist); got != want {
			t.Errorf("%s: %q, want %q", artist, got, want)
		}
	}
}
