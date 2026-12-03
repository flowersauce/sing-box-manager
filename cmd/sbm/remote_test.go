package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/erikgeiser/promptkit/textinput"
)

func TestRemoteAndLocalProfileImport(t *testing.T) {
	ctx := context.Background()
	const config = "{\n  \"outbounds\": [{\"type\": \"direct\"}]\n}"
	const privateToken = "fixture-private-token"
	mux := http.NewServeMux()
	mux.HandleFunc("/download", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/config", http.StatusFound)
	})
	mux.HandleFunc("/config", func(w http.ResponseWriter, r *http.Request) {
		if r.Referer() != "" {
			t.Error("forwarded subscription URL as Referer")
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(config))
	})
	mux.HandleFunc("/wrong", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("proxies: []")) })
	server := httptest.NewServer(mux)
	defer server.Close()
	source := server.URL + "/download?token=" + privateToken
	o := configOptions{name: "test"}
	name, b, err := o.importSource(ctx, options{}, source, nil)
	if err != nil || name != "test" || string(b) != config {
		t.Fatalf("remote import: name=%q err=%v", name, err)
	}
	for _, path := range []string{"/wrong", "/missing"} {
		_, _, err = o.importSource(ctx, options{}, server.URL+path+"?token="+privateToken, nil)
		if err == nil || strings.Contains(err.Error(), privateToken) {
			t.Fatal("expected a redacted download error")
		}
	}
	dir := t.TempDir()
	if _, _, err = o.importSource(ctx, options{}, dir, nil); err == nil {
		t.Fatal("accepted a directory")
	}
	path := filepath.Join(dir, "local.json")
	if err = os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	name, b, err = (&configOptions{}).importSource(ctx, options{}, path, nil)
	if err != nil || name != "local" || string(b) != config {
		t.Fatal("local import", name, err)
	}
}

func TestDownloadLinkVisibleAfterConfirmation(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "display")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d, restore := terminalDisplay(f)
	defer restore()
	m := textinput.NewModel(d.linkPrompt())
	m.Init()
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	const link = "https://example.test/private-token"
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(link)})
	if !strings.Contains(m.View(), "private-token") {
		t.Fatal("displayed download link")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if got := m.View(); !strings.Contains(got, link) {
		t.Fatal("unexpected confirmation")
	}
}

func TestProfileSourceEdits(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "removed.json")
	file := filepath.Join(dir, "local profile.json")
	if err := os.WriteFile(file, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		raw, previous, want string
		remote              bool
	}{
		{old, old, old, false}, {"  " + file + " ", old, file, false}, {" https://example.test/config ", old, "https://example.test/config", true},
	} {
		got, err := profileSourceValue(tc.raw, tc.previous, tc.remote)
		if got != tc.want || err != nil {
			t.Fatalf("%q => %q, %v", tc.raw, got, err)
		}
	}
	if _, err := profileSourceValue(old, file, false); err == nil {
		t.Fatal("accepted a missing replacement file")
	}
}
