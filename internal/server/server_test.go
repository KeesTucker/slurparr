package server

import (
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KeesTucker/slurparr/internal/library"
	"github.com/KeesTucker/slurparr/internal/match"
	"github.com/KeesTucker/slurparr/internal/slskd"
	"github.com/KeesTucker/slurparr/internal/slurp"
	"github.com/KeesTucker/slurparr/web"
)

// TestPagesRender renders the page and the queue with a job in every stage,
// so a template mistake fails here and not in the browser.
func TestPagesRender(t *testing.T) {
	store, err := slurp.OpenStore(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	candidate := match.Candidate{Username: "peer", Directory: `a\b`, Files: map[int]slskd.File{0: {Filename: `a\b\01 - x.flac`}}}
	_ = store.Update(func(st slurp.State) slurp.State {
		for i, stage := range []slurp.Stage{slurp.StageFinding, slurp.StageChoosing, slurp.StageDownloading, slurp.StageFailed, slurp.StageDone} {
			job := slurp.Job{ID: string(stage), Stage: stage, Title: "Title & <b>", Artist: "Artist", From: "Search", Changed: now.Add(time.Duration(i) * time.Second), ShouldRate: i == 2}
			job.Candidates = []match.Candidate{candidate}
			job.Download = &slurp.Download{Candidate: candidate, TotalBytes: 10, Bytes: 5}
			st = st.WithJob(job)
		}
		return st
	})
	templates, _ := fs.Sub(web.Files, "templates")
	static, _ := fs.Sub(web.Files, "static")
	s := &Server{Slurper: &slurp.Slurper{Store: store, Library: library.New(t.TempDir())}, Templates: templates, Static: static, Log: slog.New(slog.DiscardHandler), Context: t.Context()}
	h, err := s.Handler()
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"/":                     "slurparr",
		"/queue":                "Pick a folder",
		"/jobs/choosing/choose": "01 - x.flac",
		"/library":              "Library",
		"/static/htmx.min.js":   "htmx",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("%s: %d, no %q in %.300s", path, rec.Code, want, body)
		}
		if strings.Contains(body, "<b>") {
			t.Errorf("%s: a title went out unescaped", path)
		}
	}
}
