package tag

import (
	"bytes"
	"strings"
	"unicode/utf16"
)

// id3Size is an ID3 tag's length from its 10-byte header, header and footer
// included, or 0 if data doesn't start with one.
func id3Size(data []byte) int {
	if len(data) < 10 || string(data[:3]) != "ID3" {
		return 0
	}
	size := syncsafe(data[6:10]) + 10
	hasFooter := data[5]&0x10 != 0
	if hasFooter {
		size += 10
	}
	return min(size, len(data))
}

// skipID3 drops every ID3v2 tag at the front (some files have two).
func skipID3(data []byte) []byte {
	for n := id3Size(data); n > 0; n = id3Size(data) {
		data = data[n:]
	}
	return data
}

func syncsafe(b []byte) int {
	return int(b[0]&0x7f)<<21 | int(b[1]&0x7f)<<14 | int(b[2]&0x7f)<<7 | int(b[3]&0x7f)
}

func putSyncsafe(n int) []byte {
	return []byte{byte(n >> 21 & 0x7f), byte(n >> 14 & 0x7f), byte(n >> 7 & 0x7f), byte(n & 0x7f)}
}

type id3Frame struct {
	id   string
	body []byte
}

// id3Frames reads the frames of the first ID3v2.3 or v2.4 tag. v2.3 frame
// sizes are plain integers, v2.4's syncsafe. Unsynchronised tags aren't read.
func id3Frames(data []byte) []id3Frame {
	size := id3Size(data)
	if size == 0 || data[3] < 3 || data[5]&0x80 != 0 {
		return nil
	}
	isV24 := data[3] == 4
	tag := data[10:size]
	hasExtendedHeader := data[5]&0x40 != 0
	if hasExtendedHeader && len(tag) >= 4 {
		ext := syncsafe(tag[:4])
		if !isV24 {
			ext = int(tag[0])<<24 | int(tag[1])<<16 | int(tag[2])<<8 | int(tag[3]) + 4
		}
		tag = tag[min(ext, len(tag)):]
	}
	var frames []id3Frame
	for len(tag) >= 10 && tag[0] != 0 {
		n := int(tag[4])<<24 | int(tag[5])<<16 | int(tag[6])<<8 | int(tag[7])
		if isV24 {
			n = syncsafe(tag[4:8])
		}
		if 10+n > len(tag) {
			break
		}
		frames = append(frames, id3Frame{string(tag[:4]), tag[10 : 10+n]})
		tag = tag[10+n:]
	}
	return frames
}

func writeID3(data []byte, t Tags) ([]byte, error) {
	var keptPictures []id3Frame
	if t.Cover == nil {
		for _, f := range id3Frames(data) {
			if f.id == "APIC" {
				keptPictures = append(keptPictures, f)
			}
		}
	}
	audio := skipID3(data)
	hasID3v1 := len(audio) >= 128 && string(audio[len(audio)-128:len(audio)-125]) == "TAG"
	if hasID3v1 {
		audio = audio[:len(audio)-128]
	}

	var frames bytes.Buffer
	frame := func(id string, body []byte) {
		frames.WriteString(id)
		frames.Write(putSyncsafe(len(body)))
		frames.Write([]byte{0, 0})
		frames.Write(body)
	}
	text := func(id string, values ...string) {
		joined := strings.Join(values, "\x00")
		if joined != "" {
			frame(id, append([]byte{3}, joined...))
		}
	}
	userText := func(desc string, values ...string) {
		joined := strings.Join(values, "\x00")
		if joined != "" {
			frame("TXXX", append(append([]byte{3}, desc...), append([]byte{0}, joined...)...))
		}
	}
	text("TIT2", t.Title)
	text("TPE1", t.Artist)
	userText("ARTISTS", t.Artists...)
	text("TALB", t.Album)
	text("TPE2", t.AlbumArtist)
	if t.TrackNumber > 0 {
		text("TRCK", numberOf(t.TrackNumber, t.TrackTotal))
	}
	if t.DiscNumber > 0 {
		text("TPOS", numberOf(t.DiscNumber, t.DiscTotal))
	}
	text("TDRC", t.Date)
	if t.RecordingID != "" {
		frame("UFID", append([]byte("http://musicbrainz.org\x00"), t.RecordingID...))
	}
	userText("MusicBrainz Release Track Id", t.ReleaseTrackID)
	userText("MusicBrainz Album Id", t.ReleaseID)
	userText("MusicBrainz Release Group Id", t.ReleaseGroupID)
	userText("MusicBrainz Artist Id", t.ArtistIDs...)
	userText("MusicBrainz Album Artist Id", t.AlbumArtistIDs...)
	if t.Cover != nil {
		mime := coverMIME(t.Cover)
		body := append(append([]byte{3}, mime...), 0, 3, 0)
		frame("APIC", append(body, t.Cover...))
	}
	for _, f := range keptPictures {
		frame(f.id, f.body)
	}
	frames.Write(make([]byte, 2048)) // padding

	var out bytes.Buffer
	out.Write([]byte{'I', 'D', '3', 4, 0, 0})
	out.Write(putSyncsafe(frames.Len()))
	out.Write(frames.Bytes())
	out.Write(audio)
	return out.Bytes(), nil
}

func readID3(data []byte) (IDs, error) {
	var ids IDs
	for _, f := range id3Frames(data) {
		switch f.id {
		case "UFID":
			owner, id, found := bytes.Cut(f.body, []byte{0})
			if found && string(owner) == "http://musicbrainz.org" {
				ids.RecordingID = string(id)
			}
		case "TXXX":
			if desc, value, ok := userTextFrame(f.body); ok && desc == "MusicBrainz Album Id" {
				ids.ReleaseID = value
			}
		case "TIT2":
			ids.Title = textFrame(f.body)
		case "TPE1":
			ids.Artist = textFrame(f.body)
		}
	}
	return ids, nil
}

// textFrame reads a text frame's first value in any of ID3's four encodings.
func textFrame(body []byte) string {
	if len(body) < 1 {
		return ""
	}
	encoding, rest := body[0], body[1:]
	var text string
	switch encoding {
	case 0:
		runes := make([]rune, len(rest))
		for i, b := range rest {
			runes[i] = rune(b)
		}
		text = string(runes)
	case 1, 2:
		text = decodeUTF16(rest, encoding == 2)
	default:
		text = string(rest)
	}
	first, _, _ := strings.Cut(text, "\x00")
	return first
}

// decodeUTF16 reads UTF-16 text, its byte order from a BOM, else big-endian if isBigEndian.
func decodeUTF16(b []byte, isBigEndian bool) string {
	if len(b) >= 2 && b[0] == 0xff && b[1] == 0xfe {
		b, isBigEndian = b[2:], false
	} else if len(b) >= 2 && b[0] == 0xfe && b[1] == 0xff {
		b, isBigEndian = b[2:], true
	}
	units := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		if isBigEndian {
			units = append(units, uint16(b[i])<<8|uint16(b[i+1]))
		} else {
			units = append(units, uint16(b[i+1])<<8|uint16(b[i]))
		}
	}
	return string(utf16.Decode(units))
}

// userTextFrame reads a TXXX frame's description and first value. IDs are
// ASCII, so ISO-8859-1 and UTF-8 read as is and UTF-16 drops its high bytes.
func userTextFrame(body []byte) (desc, value string, ok bool) {
	if len(body) < 2 {
		return "", "", false
	}
	encoding, rest := body[0], body[1:]
	if encoding == 1 || encoding == 2 {
		parts := splitUTF16(rest)
		if len(parts) < 2 {
			return "", "", false
		}
		return parts[0], parts[1], true
	}
	d, v, found := bytes.Cut(rest, []byte{0})
	if !found {
		return "", "", false
	}
	first, _, _ := bytes.Cut(v, []byte{0})
	return string(d), string(first), true
}

// splitUTF16 splits UTF-16 strings at their two-byte nulls, dropping BOMs and
// keeping only the ASCII characters.
func splitUTF16(b []byte) []string {
	var parts []string
	var cur []byte
	isBigEndian := false
	for i := 0; i+1 < len(b); i += 2 {
		hi, lo := b[i], b[i+1]
		switch {
		case hi == 0xff && lo == 0xfe:
			isBigEndian = false
			continue
		case hi == 0xfe && lo == 0xff:
			isBigEndian = true
			continue
		}
		if !isBigEndian {
			hi, lo = lo, hi
		}
		if hi == 0 && lo == 0 {
			parts = append(parts, string(cur))
			cur = nil
			continue
		}
		if hi == 0 && lo < 0x80 {
			cur = append(cur, lo)
		}
	}
	return append(parts, string(cur))
}
