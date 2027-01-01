package webui

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

func TestEmbeddedConsoleAssets(t *testing.T) {
	assets := Assets()
	index, err := fs.ReadFile(assets, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(index), "<title>Fuse") || !strings.Contains(string(index), "id=\"root\"") {
		t.Fatal("index is not the console entry point")
	}
	ref := regexp.MustCompile(`(?:src|href)="/?(assets/[^"]+\.(?:js|css))"`)
	files := ref.FindAllStringSubmatch(string(index), -1)
	if len(files) < 2 {
		t.Fatalf("bundled script and stylesheet missing: %s", index)
	}
	for _, match := range files {
		data, err := fs.ReadFile(assets, match[1])
		if err != nil || len(data) == 0 {
			t.Fatalf("embedded reference %q unavailable: %v", match[1], err)
		}
	}
	licenses, err := fs.ReadFile(assets, "THIRD_PARTY_NOTICES.md")
	if err != nil || len(licenses) == 0 {
		t.Fatalf("embedded third-party notices missing: %v", err)
	}
	for _, path := range []string{"../go.mod", "assets/../../go.mod", "node_modules/react/package.json"} {
		if _, err := fs.ReadFile(assets, path); err == nil {
			t.Fatalf("non-bundle path %q exposed", path)
		}
	}
}
