# slurparr

Keep it lean: Go's standard library only (no go.sum), html/template and htmx,
plain CSS. No node toolchain, no frontend framework, no Go dependencies
without asking Kees.

- The look is shelfarr's (EB Garamond, Playfair Display, its cards and buttons)
  in plum purple, in `web/static/slurparr.css`. Not kees-ds.
- htmx is vendored at `web/static/htmx.min.js` (2.0.11, npm `htmx.org`);
  Renovate doesn't bump it.
- Tags are written by hand in `internal/tag` (FLAC Vorbis comments, ID3v2.4).
  Only FLAC and MP3 are downloaded, so there are no other writers.
- `slurp.State` is one immutable value: change it through `Store.Update` or
  `Store.UpdateJob` with a new copy, never in place.
- Only Spotify liked songs are rated (`Job.ShouldRate`). Weekly playlists and
  searches never are.
- Liked songs come from Spotify's Web API, read hourly (`internal/spotify`).
  Reading a library needs the user's login, so the page's Link Spotify runs
  it once and the refresh token lives in the state. The Spotify app needs
  `SPOTIFY_REDIRECT_URL` (the page's `/spotify/callback`) listed as a
  redirect URI.
- Downloads are checked by sound before filing (`internal/acoustid`, with
  `ACOUSTID_API_KEY`): a file AcoustID knows as another song drops its
  folder. The image carries chromaprint's static `fpcalc`, pinned in the
  Dockerfile.
- ListenBrainz playlists are mirrored to Plex playlists of the same title,
  hourly (`mirrorInPlex`): this week's Weekly Jams and Weekly Exploration,
  and the user's own. Songs are matched by recording ID, so only songs in the
  library with MusicBrainz IDs make it in.
- Lint with `golangci-lint run ./...`; tests need ffmpeg.
