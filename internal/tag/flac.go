package tag

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strconv"
	"strings"
)

const (
	flacStreamInfo    = 0
	flacPadding       = 1
	flacVorbisComment = 4
	flacPicture       = 6
)

type flacBlock struct {
	kind byte
	body []byte
}

// splitFLAC returns the metadata blocks and the audio frames after them. An
// ID3 tag someone stuck on the front is dropped.
func splitFLAC(data []byte) ([]flacBlock, []byte, error) {
	data = skipID3(data)
	if !bytes.HasPrefix(data, []byte("fLaC")) {
		return nil, nil, errors.New("not a FLAC file")
	}
	pos := 4
	var blocks []flacBlock
	for {
		if pos+4 > len(data) {
			return nil, nil, errors.New("FLAC metadata runs past the end")
		}
		header := data[pos]
		size := int(data[pos+1])<<16 | int(data[pos+2])<<8 | int(data[pos+3])
		pos += 4
		if pos+size > len(data) {
			return nil, nil, errors.New("FLAC metadata block runs past the end")
		}
		blocks = append(blocks, flacBlock{header & 0x7f, data[pos : pos+size]})
		pos += size
		isLastBlock := header&0x80 != 0
		if isLastBlock {
			return blocks, data[pos:], nil
		}
	}
}

func writeFLAC(data []byte, t Tags) ([]byte, error) {
	blocks, audio, err := splitFLAC(data)
	if err != nil {
		return nil, err
	}
	var kept []flacBlock
	for _, b := range blocks {
		isOldTagOrPadding := b.kind == flacVorbisComment || b.kind == flacPadding
		isReplacedPicture := b.kind == flacPicture && t.Cover != nil
		if !isOldTagOrPadding && !isReplacedPicture {
			kept = append(kept, b)
		}
	}
	if len(kept) == 0 || kept[0].kind != flacStreamInfo {
		return nil, errors.New("FLAC has no STREAMINFO first")
	}
	kept = append(kept, flacBlock{flacVorbisComment, vorbisComment(t)})
	if t.Cover != nil {
		kept = append(kept, flacBlock{flacPicture, flacPictureBlock(t.Cover)})
	}
	// Padding lets a later tag edit skip rewriting the audio.
	kept = append(kept, flacBlock{flacPadding, make([]byte, 4096)})

	var out bytes.Buffer
	out.WriteString("fLaC")
	for i, b := range kept {
		header := b.kind
		if i == len(kept)-1 {
			header |= 0x80
		}
		size := len(b.body)
		if size >= 1<<24 {
			return nil, errors.New("a FLAC metadata block can't pass 16 MB: the cover's too big")
		}
		out.Write([]byte{header, byte(size >> 16), byte(size >> 8), byte(size)})
		out.Write(b.body)
	}
	out.Write(audio)
	return out.Bytes(), nil
}

func vorbisComment(t Tags) []byte {
	var fields []string
	add := func(key, value string) {
		if value != "" {
			fields = append(fields, key+"="+value)
		}
	}
	add("TITLE", t.Title)
	add("ARTIST", t.Artist)
	for _, a := range t.Artists {
		add("ARTISTS", a)
	}
	add("ALBUM", t.Album)
	add("ALBUMARTIST", t.AlbumArtist)
	if t.TrackNumber > 0 {
		add("TRACKNUMBER", strconv.Itoa(t.TrackNumber))
	}
	if t.TrackTotal > 0 {
		add("TRACKTOTAL", strconv.Itoa(t.TrackTotal))
	}
	if t.DiscNumber > 0 {
		add("DISCNUMBER", strconv.Itoa(t.DiscNumber))
	}
	if t.DiscTotal > 0 {
		add("DISCTOTAL", strconv.Itoa(t.DiscTotal))
	}
	add("DATE", t.Date)
	add("MUSICBRAINZ_TRACKID", t.RecordingID)
	add("MUSICBRAINZ_RELEASETRACKID", t.ReleaseTrackID)
	add("MUSICBRAINZ_ALBUMID", t.ReleaseID)
	add("MUSICBRAINZ_RELEASEGROUPID", t.ReleaseGroupID)
	for _, id := range t.ArtistIDs {
		add("MUSICBRAINZ_ARTISTID", id)
	}
	for _, id := range t.AlbumArtistIDs {
		add("MUSICBRAINZ_ALBUMARTISTID", id)
	}

	var b bytes.Buffer
	writeLE := func(s string) {
		_ = binary.Write(&b, binary.LittleEndian, uint32(len(s)))
		b.WriteString(s)
	}
	writeLE("slurparr")
	_ = binary.Write(&b, binary.LittleEndian, uint32(len(fields)))
	for _, f := range fields {
		writeLE(f)
	}
	return b.Bytes()
}

func flacPictureBlock(cover []byte) []byte {
	var b bytes.Buffer
	be := func(n int) { _ = binary.Write(&b, binary.BigEndian, uint32(n)) }
	mime := coverMIME(cover)
	be(3) // front cover
	be(len(mime))
	b.WriteString(mime)
	be(0) // no description
	be(0) // width, height, depth and colours may be 0: unknown
	be(0)
	be(0)
	be(0)
	be(len(cover))
	b.Write(cover)
	return b.Bytes()
}

func readFLAC(data []byte) (IDs, error) {
	blocks, _, err := splitFLAC(data)
	if err != nil {
		return IDs{}, err
	}
	var ids IDs
	for _, b := range blocks {
		if b.kind != flacVorbisComment {
			continue
		}
		for key, value := range vorbisFields(b.body) {
			switch key {
			case "MUSICBRAINZ_TRACKID":
				ids.RecordingID = value
			case "MUSICBRAINZ_ALBUMID":
				ids.ReleaseID = value
			case "TITLE":
				ids.Title = value
			case "ARTIST":
				ids.Artist = value
			}
		}
	}
	return ids, nil
}

// vorbisFields reads a comment block's fields, uppercasing keys; the last of
// a repeated key wins, which is fine for IDs.
func vorbisFields(body []byte) map[string]string {
	fields := map[string]string{}
	r := bytes.NewReader(body)
	readString := func() (string, bool) {
		var n uint32
		if binary.Read(r, binary.LittleEndian, &n) != nil || int(n) > r.Len() {
			return "", false
		}
		s := make([]byte, n)
		_, _ = r.Read(s)
		return string(s), true
	}
	if _, ok := readString(); !ok {
		return fields
	}
	var count uint32
	if binary.Read(r, binary.LittleEndian, &count) != nil {
		return fields
	}
	for range count {
		f, ok := readString()
		if !ok {
			break
		}
		if key, value, found := strings.Cut(f, "="); found {
			fields[strings.ToUpper(key)] = value
		}
	}
	return fields
}
