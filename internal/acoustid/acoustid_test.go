package acoustid

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// fakeFpcalc is a script that prints what fpcalc -json would.
func fakeFpcalc(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fpcalc")
	script := "#!/bin/sh\necho '{\"duration\": 227.4, \"fingerprint\": \"AQAAfake\"}'\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestIdentifyKeepsOnlyConfidentResults(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("client") != "key" || r.Form.Get("duration") != "227" || r.Form.Get("fingerprint") != "AQAAfake" {
			_, _ = fmt.Fprint(w, `{"status": "error", "error": {"message": "bad request"}}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"status": "ok", "results": [
			{"score": 0.97, "recordings": [{"id": "house", "title": "Deep Inside", "artists": [{"name": "Some DJ"}]}]},
			{"score": 0.4, "recordings": [{"id": "near-miss", "title": "Other"}]}]}`)
	}))
	defer server.Close()
	c := New("key", server.Client())
	c.BaseURL, c.Fpcalc = server.URL, fakeFpcalc(t)
	recordings, err := c.Identify(t.Context(), "song.mp3")
	if err != nil {
		t.Fatal(err)
	}
	if len(recordings) != 1 || recordings[0].ID != "house" || recordings[0].Artists[0] != "Some DJ" {
		t.Errorf("recordings %+v", recordings)
	}
}

func TestIdentifySaysWhyAcoustIDRefused(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"status": "error", "error": {"message": "invalid API key"}}`)
	}))
	defer server.Close()
	c := New("wrong", server.Client())
	c.BaseURL, c.Fpcalc = server.URL, fakeFpcalc(t)
	if _, err := c.Identify(t.Context(), "song.mp3"); err == nil || err.Error() != "acoustid: invalid API key" {
		t.Errorf("err %v", err)
	}
}
