# slurparr

Keep it lean: Go's standard library only (no go.sum), html/template and htmx,
plain CSS. No node toolchain, no frontend framework, no Go dependencies
without asking Kees.

- The look is shelfarr's (EB Garamond, Playfair Display, its cards and buttons)
  in moss green, in `web/static/slurparr.css`. Not kees-ds.
- htmx is vendored at `web/static/htmx.min.js` (2.0.11, npm `htmx.org`);
  Renovate doesn't bump it.
- Tags are written by hand in `internal/tag` (FLAC Vorbis comments, ID3v2.4).
  Only FLAC and MP3 are downloaded, so there are no other writers.
- `slurp.State` is one immutable value: change it through `Store.Update` or
  `Store.UpdateJob` with a new copy, never in place.
- Only Spotify liked songs are rated (`Job.ShouldRate`). Weekly playlists and
  searches never are.
- Lint with `golangci-lint run ./...`; tests need ffmpeg.
