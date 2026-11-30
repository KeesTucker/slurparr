# slurparr

Gets songs and albums off Soulseek and into a Plex music library, tagged
properly. Search MusicBrainz, hit Get, and slurparr does the rest:

1. **Find**: works out the release and its tracks on MusicBrainz.
2. **Search**: searches Soulseek through [slskd](https://github.com/slskd/slskd)
   and ranks each peer's folder by title, artist, length and format (FLAC, then
   320 MP3). A sure match downloads straight away; otherwise it waits for you to
   pick a folder.
3. **Download**: slskd downloads the folder as a batch into
   `slurparr/<job>-<try>`. A failed or stalled folder sends the job back to
   search. Every 10 minutes, folders no active job is waiting on are deleted,
   so anything Syncthing brings back is cleared again.
4. **File**: writes tags from MusicBrainz (IDs, track numbers, cover art), drops
   the uploader's, and moves each file to `Artist/Album (Year)/03 - Title.flac`.
5. **Rate**: liked songs get four stars in Plex once it scans them in.

It also downloads ListenBrainz's Weekly Exploration and Weekly Jams, and your
own ListenBrainz playlists (private ones too, with your token) again whenever
you change one. And it imports Spotify liked songs from `YourLibrary.json`
(account data export); songs MusicBrainz doesn't know are tagged with
Spotify's names.

"Adopt the library" re-tags every file that already has MusicBrainz IDs (from
Lidarr or Picard) and moves it into slurparr's layout.

## Running it

Go and nothing else: the standard library, html/template, and htmx in
`web/static`. The image is distroless and runs as nonroot.

| Variable | Default | |
|---|---|---|
| `SLSKD_URL`, `SLSKD_API_KEY` | | slskd 0.26 or later, a read-write key |
| `DOWNLOADS_DIR` | `/downloads` | slskd's downloads folder, as slurparr sees it |
| `LIBRARY_DIR` | `/music` | the music library |
| `PLEX_URL`, `PLEX_TOKEN`, `PLEX_SECTION_ID` | | optional: scans and ratings |
| `PLEX_LIBRARY_DIR` | `/data/music` | the library as Plex sees it |
| `LISTENBRAINZ_USER`, `LISTENBRAINZ_TOKEN` | | optional: weekly playlists (the token for private ones) |
| `STATE_PATH` | `/data/state.json` | the queue |
| `WORKERS` | `4` | jobs moving at once |
| `LISTEN_ADDR` | `:8080` | |

There's no login: keep it behind a VPN or an authenticating proxy.

## Developing

```sh
go test ./...   # the tag and job tests need ffmpeg, and skip without it
go run .        # with the variables above
```
