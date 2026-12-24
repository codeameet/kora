package manifest

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseValidManifest(t *testing.T) {
	src := `# Rover controller manifest
[package]
name = "rover_ctrl"
version = "0.1.0"
entry = "src/app.kora"
target = "linux-arm64"
freestanding = false
links = ["hal/sim_hal.c", "lib/foo.o"]
`
	m, err := Parse(src)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if m.Name != "rover_ctrl" || m.Version != "0.1.0" || m.Entry != "src/app.kora" || m.Target != "linux-arm64" || m.Freestanding {
		t.Fatalf("unexpected manifest: %+v", m)
	}
	wantLinks := []string{"hal/sim_hal.c", "lib/foo.o"}
	if !reflect.DeepEqual(m.Links, wantLinks) {
		t.Fatalf("links = %v, want %v", m.Links, wantLinks)
	}
}

func TestParseDefaultsAndErrors(t *testing.T) {
	m, err := Parse("[package]\nname = \"demo\"\n")
	if err != nil {
		t.Fatalf("Parse minimal failed: %v", err)
	}
	if m.Entry != DefaultEntry {
		t.Fatalf("default entry = %q, want %q", m.Entry, DefaultEntry)
	}

	bad := []struct {
		name string
		src  string
		want string
	}{
		{"missing_name", "[package]\nversion = \"1.0\"\n", "name"},
		{"unknown_section", "[deps]\na = \"1\"\n", "unsupported section"},
		{"unknown_key", "[package]\nname = \"x\"\nfoo = \"bar\"\n", "unknown [package] key"},
		{"bad_bool", "[package]\nname = \"x\"\nfreestanding = yes\n", "boolean"},
		{"bad_links", "[package]\nname = \"x\"\nlinks = [123]\n", "double-quoted"},
	}
	for _, tc := range bad {
		if _, err := Parse(tc.src); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err = %v, want substring %q", tc.name, err, tc.want)
		}
	}
}

func TestDiscover(t *testing.T) {
	dir := t.TempDir()
	m, err := Discover(dir)
	if err != nil || m != nil {
		t.Fatalf("Discover empty dir = (%v, %v), want (nil, nil)", m, err)
	}
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte("[package]\nname = \"proj\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err = Discover(dir)
	if err != nil || m == nil {
		t.Fatalf("Discover populated dir = (%v, %v)", m, err)
	}
	if m.EntryPath() != filepath.Join(dir, "src", "main.kora") {
		t.Fatalf("EntryPath = %q", m.EntryPath())
	}
}
