package match

import (
	"testing"

	"github.com/KeesTucker/slurparr/internal/slskd"
)

func peer(name string, free bool, files ...slskd.File) slskd.Response {
	return slskd.Response{Username: name, HasFreeUploadSlot: free, UploadSpeed: 2 << 20, Files: files}
}

func TestRankPrefersTheRightVersionInFLAC(t *testing.T) {
	want := []Want{{Artist: "Charli xcx", Title: "360", LengthSeconds: 133}}
	responses := []slskd.Response{
		peer("sped", true, slskd.File{Filename: `m\Charli XCX\360 (sped up).flac`, LengthSeconds: 110}),
		peer("mp3", true, slskd.File{Filename: `m\Charli XCX - BRAT\06 - 360.mp3`, BitRate: 320, LengthSeconds: 133}),
		peer("flac", true, slskd.File{Filename: `m\Charli XCX - BRAT\06 - 360.flac`, LengthSeconds: 134}),
		peer("wrong-length", true, slskd.File{Filename: `m\Charli XCX\360.flac`, LengthSeconds: 200}),
		peer("ogg", true, slskd.File{Filename: `m\Charli XCX\360.ogg`, LengthSeconds: 133}),
	}
	ranked := Rank(want, responses, nil)
	if len(ranked) != 2 {
		t.Fatalf("got %d candidates, want the FLAC and the MP3: %+v", len(ranked), ranked)
	}
	if ranked[0].Username != "flac" || !ranked[0].IsSure {
		t.Errorf("first is %s (sure %v), want a sure FLAC", ranked[0].Username, ranked[0].IsSure)
	}
}

func TestRankSkipsCleanCopiesEvenWhenOnlyTheFolderSaysSo(t *testing.T) {
	want := []Want{{Artist: "Kendrick Lamar", Title: "Not Like Us", Album: "GNX", LengthSeconds: 274}}
	responses := []slskd.Response{
		peer("clean-folder", true, slskd.File{Filename: `m\Kendrick Lamar - Not Like Us (Clean)\01 - Not Like Us.flac`, LengthSeconds: 274}),
		peer("censored", true, slskd.File{Filename: `m\Kendrick Lamar\Not Like Us [Censored].flac`, LengthSeconds: 274}),
		peer("radio", true, slskd.File{Filename: `m\Radio Hits 2024\Kendrick Lamar - Not Like Us.flac`, LengthSeconds: 274}),
		peer("explicit", false, slskd.File{Filename: `m\Kendrick Lamar\Not Like Us.mp3`, BitRate: 320, LengthSeconds: 274}),
	}
	ranked := Rank(want, responses, nil)
	if len(ranked) != 1 || ranked[0].Username != "explicit" {
		t.Errorf("ranked %+v, want only the explicit copy", ranked)
	}
}

func TestACleanWordInTheSongItselfIsFine(t *testing.T) {
	want := []Want{{Artist: "Radio Moscow", Title: "Not for Radio", LengthSeconds: 200}}
	responses := []slskd.Response{peer("a", true, slskd.File{Filename: `m\Radio Moscow\Not for Radio.flac`, LengthSeconds: 200})}
	if ranked := Rank(want, responses, nil); len(ranked) != 1 {
		t.Errorf("ranked %+v, want the song: radio is in its own name", ranked)
	}
}

// TestALowBitrateMP3IsTakenLast is Cook Thugless's Mosh Pit, only ever on Soulseek at 137 kbps.
func TestALowBitrateMP3IsTakenLast(t *testing.T) {
	want := []Want{{Artist: "Cook Thugless", Title: "Mosh Pit", LengthSeconds: 159}}
	poorRip := peer("poor", true, slskd.File{Filename: `m\Cook Thugless\Mosh Pit\Mosh Pit.mp3`, BitRate: 137, LengthSeconds: 159})
	if ranked := Rank(want, []slskd.Response{poorRip}, nil); len(ranked) != 1 || !ranked[0].IsSure {
		t.Fatalf("the only copy wasn't taken: %+v", ranked)
	}
	good := peer("good", false, slskd.File{Filename: `m\Cook Thugless\Mosh Pit.mp3`, BitRate: 192, LengthSeconds: 159})
	if ranked := Rank(want, []slskd.Response{poorRip, good}, nil); ranked[0].Username != "good" {
		t.Errorf("took the %s copy over a 192", ranked[0].Username)
	}
}

func TestRankSkipsFoldersThatFailed(t *testing.T) {
	want := []Want{{Artist: "Yeat", Title: "ILUV", LengthSeconds: 120}}
	responses := []slskd.Response{peer("a", true, slskd.File{Filename: `x\Yeat\ILUV.flac`, LengthSeconds: 120})}
	if got := Rank(want, responses, map[string]bool{`a|x\Yeat`: true}); len(got) != 0 {
		t.Errorf("a tried folder came back: %+v", got)
	}
}

func TestAlbumFolderNeedsEveryTrackToBeSure(t *testing.T) {
	wants := []Want{
		{Artist: "KNEECAP", Title: "Fenian", Number: 1, LengthSeconds: 200},
		{Artist: "KNEECAP", Title: "Guilty Conscience", Number: 2, LengthSeconds: 180},
	}
	full := peer("full", true,
		slskd.File{Filename: `KNEECAP - Fine Art\01 Fenian.flac`, LengthSeconds: 200},
		slskd.File{Filename: `KNEECAP - Fine Art\02 Guilty Conscience.flac`, LengthSeconds: 181},
	)
	half := peer("half", true, slskd.File{Filename: `KNEECAP - Fine Art\01 Fenian.flac`, LengthSeconds: 200})
	ranked := Rank(wants, []slskd.Response{half, full}, nil)
	if ranked[0].Username != "full" || !ranked[0].IsSure || len(ranked[0].Files) != 2 {
		t.Errorf("first is %+v, want the full folder, sure", ranked[0])
	}
	if ranked[1].IsSure {
		t.Error("a folder missing a track is sure")
	}
}

func TestUnknownLengthNeedsTheWholeArtist(t *testing.T) {
	want := []Want{{Artist: "Savage Ga$p", Title: "why do I still care?"}}
	whole := peer("whole", true, slskd.File{Filename: `dl\Savage Gasp - why do I still care.mp3`, BitRate: 320})
	part := peer("part", true, slskd.File{Filename: `dl\Savage - why do I still care.mp3`, BitRate: 320})
	for _, c := range Rank(want, []slskd.Response{whole, part}, nil) {
		if wantSure := c.Username == "whole"; c.IsSure != wantSure {
			t.Errorf("%s sure = %v", c.Username, c.IsSure)
		}
	}
}

func TestHasTrackNumber(t *testing.T) {
	for name, want := range map[string]bool{"03 - Song.flac": true, "3. Song.flac": true, "1-03 Song.flac": true, "13 Song.flac": false, "Song 3.flac": false} {
		if got := hasTrackNumber(name, 3); got != want {
			t.Errorf("%q: %v, want %v", name, got, want)
		}
	}
}
