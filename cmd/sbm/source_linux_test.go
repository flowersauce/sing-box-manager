package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLocalSourceSymlinkParent(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	for _, dir := range []string{"first/child", "second/child"} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"first", "second"} {
		if err := os.WriteFile(name+"/config.json", []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("first/child", "link"); err != nil {
		t.Fatal(err)
	}

	const path = "link/../config.json"
	for _, raw := range []string{path, root + "/" + path} {
		saved, err := profileSourceValue(raw, "", false)
		if err != nil {
			t.Fatal(err)
		}
		checkSourceContent(t, saved, "first")
	}
	var imported configOptions
	_, data, err := imported.importSource(t.Context(), options{}, path, nil)
	if err != nil || string(data) != "first" {
		t.Fatalf("import %q: %v", data, err)
	}
	checkSourceContent(t, imported.source, "first")

	// A later update should follow the user's link from any working directory.
	if err := os.Remove("link"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("second/child", "link"); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	var refresh configOptions
	_, data, err = refresh.importSource(t.Context(), options{}, imported.source, nil)
	if err != nil || string(data) != "second" {
		t.Fatalf("refresh %q: %v", data, err)
	}
}

func checkSourceContent(t *testing.T, path, want string) {
	t.Helper()
	if !filepath.IsAbs(path) {
		t.Fatalf("relative source %q", path)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Fatalf("reading saved source %q: got %q, %v", path, data, err)
	}
}
