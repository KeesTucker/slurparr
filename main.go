// Command slurparr downloads songs and albums from Soulseek through slskd,
// tags them from MusicBrainz and files them into a Plex music library. It
// also downloads ListenBrainz's weekly playlists and Spotify liked songs.
package main

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/KeesTucker/slurparr/internal/acoustid"
	"github.com/KeesTucker/slurparr/internal/library"
	"github.com/KeesTucker/slurparr/internal/listenbrainz"
	"github.com/KeesTucker/slurparr/internal/musicbrainz"
	"github.com/KeesTucker/slurparr/internal/plex"
	"github.com/KeesTucker/slurparr/internal/server"
	"github.com/KeesTucker/slurparr/internal/slskd"
	"github.com/KeesTucker/slurparr/internal/slurp"
	"github.com/KeesTucker/slurparr/internal/spotify"
	"github.com/KeesTucker/slurparr/web"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	slskdURL, slskdKey := os.Getenv("SLSKD_URL"), os.Getenv("SLSKD_API_KEY")
	if slskdURL == "" || slskdKey == "" {
		return errors.New("SLSKD_URL and SLSKD_API_KEY are required")
	}
	store, err := slurp.OpenStore(env("STATE_PATH", "/data/state.json"))
	if err != nil {
		return err
	}
	workers, _ := strconv.Atoi(env("WORKERS", "4"))
	slurper := &slurp.Slurper{
		Store:       store,
		Library:     library.New(env("LIBRARY_DIR", "/music")),
		MusicBrainz: musicbrainz.New("https://musicbrainz.org", nil),
		Slskd:       slskd.New(slskdURL, slskdKey, nil),
		Config: slurp.Config{
			DownloadsDir:     env("DOWNLOADS_DIR", "/downloads"),
			PlexLibraryRoot:  env("PLEX_LIBRARY_DIR", "/data/music"),
			ListenBrainzUser: os.Getenv("LISTENBRAINZ_USER"),
			Workers:          workers,
			SearchGap:        6 * time.Second,
		},
		Log: log,
		Now: time.Now,
	}
	if url, token, section := os.Getenv("PLEX_URL"), os.Getenv("PLEX_TOKEN"), os.Getenv("PLEX_SECTION_ID"); url != "" && token != "" && section != "" {
		slurper.Plex = plex.New(url, token, section, nil)
	}
	if slurper.Config.ListenBrainzUser != "" {
		slurper.ListenBrainz = listenbrainz.New("https://api.listenbrainz.org", nil).WithToken(os.Getenv("LISTENBRAINZ_TOKEN"))
	}
	// The redirect URL must be listed on the Spotify app, as the page's own /spotify/callback.
	if id, secret, redirectURL := os.Getenv("SPOTIFY_CLIENT_ID"), os.Getenv("SPOTIFY_CLIENT_SECRET"), os.Getenv("SPOTIFY_REDIRECT_URL"); id != "" && secret != "" && redirectURL != "" {
		slurper.Spotify = spotify.New(id, secret, redirectURL, nil)
	}
	if key := os.Getenv("ACOUSTID_API_KEY"); key != "" {
		slurper.AcoustID = acoustid.New(key, nil)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	templates, err := fs.Sub(web.Files, "templates")
	if err != nil {
		return err
	}
	static, err := fs.Sub(web.Files, "static")
	if err != nil {
		return err
	}
	handler, err := (&server.Server{Slurper: slurper, Templates: templates, Static: static, Log: log, Context: ctx}).Handler()
	if err != nil {
		return err
	}
	srv := &http.Server{Addr: env("LISTEN_ADDR", ":8080"), Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server", "err", err)
			stop()
		}
	}()
	log.Info("starting", "addr", srv.Addr, "plex", slurper.Plex != nil, "listenbrainz", slurper.Config.ListenBrainzUser, "spotify", slurper.Spotify != nil, "acoustid", slurper.AcoustID != nil)
	slurper.Run(ctx)
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(shutdown)
}

func healthcheck() int {
	_, port, err := net.SplitHostPort(env("LISTEN_ADDR", ":8080"))
	if err != nil {
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+port+"/healthz", nil)
	if err != nil {
		return 1
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 1
	}
	_ = resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return 1
	}
	return 0
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
