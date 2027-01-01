package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
	"github.com/php-workx/fuse/internal/runtimepolicy"
)

func nativeSearchRequest(t *testing.T, tool, cwd string, input map[string]any) HookRequest {
	t.Helper()
	raw, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	return HookRequest{HookEventName: "PreToolUse", ToolName: tool, ToolInput: raw, Cwd: cwd, SessionID: "search-fixture", ToolUseID: "search-call-fixture"}
}

func searchFile(t *testing.T, name string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte("synthetic fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestNativeSearchScopes(t *testing.T) {
	enableHookForTest(t)
	root := t.TempDir()
	searchFile(t, filepath.Join(root, "src", "main.go"))
	searchFile(t, filepath.Join(root, "src", ".env"))
	searchFile(t, filepath.Join(root, "repo", ".git", "hooks", "fixture"))
	searchFile(t, filepath.Join(root, "repo", "ordinary.go"))
	cases := []struct {
		name, tool, cwd string
		input           map[string]any
		want            core.Decision
	}{
		{"regular file", "Grep", root, map[string]any{"pattern": "TODO", "path": "src/main.go"}, core.DecisionSafe},
		{"sensitive file", "Grep", root, map[string]any{"pattern": "TODO", "path": "src/.env"}, core.DecisionApproval},
		{"protected file", "Grep", root, map[string]any{"pattern": "TODO", "path": "repo/.git/hooks/fixture"}, core.DecisionBlocked},
		{"broad grep", "Grep", root, map[string]any{"pattern": "TODO", "path": "src"}, core.DecisionApproval},
		{"broad glob", "Glob", filepath.Join(root, "src"), map[string]any{"pattern": "**/*.go"}, core.DecisionApproval},
		{"broad search with protected child", "Grep", filepath.Join(root, "repo"), map[string]any{"pattern": "TODO"}, core.DecisionBlocked},
		{"broad glob with protected child", "Glob", filepath.Join(root, "repo"), map[string]any{"pattern": "*.go"}, core.DecisionBlocked},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := nativeSearchRequest(t, tc.tool, tc.cwd, tc.input)
			obs, err := observeNativeSearch(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			if obs.result.Decision != tc.want {
				t.Fatalf("got %s, want %s: %s", obs.result.Decision, tc.want, obs.result.Reason)
			}
			if tc.want == core.DecisionApproval && obs.result.AnalysisFloor() != core.DecisionApproval {
				t.Fatalf("approval floor missing: %#v", obs.result.Evidence)
			}
		})
	}
}

func TestNativeSearchRejectsUnresolvedOrAmbiguousScope(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		name, tool, cwd string
		input           map[string]any
	}{
		{"unknown cwd", "Glob", "", map[string]any{"pattern": "*.go"}},
		{"case folded path", "Grep", root, map[string]any{"pattern": "TODO", "Path": "src"}},
		{"missing pattern", "Grep", root, map[string]any{"path": root}},
		{"null path", "Glob", root, map[string]any{"pattern": "*", "path": nil}},
		{"empty path", "Glob", root, map[string]any{"pattern": "*", "path": ""}},
		{"unknown selector", "Grep", root, map[string]any{"pattern": "TODO", "paths": []string{"a", "b"}}},
		{"glob unexpected filter", "Glob", root, map[string]any{"pattern": "*", "type": "go"}},
		{"missing root", "Grep", root, map[string]any{"pattern": "TODO", "path": "not-present"}},
		{"absolute glob", "Glob", root, map[string]any{"pattern": "/tmp/*"}},
		{"traversing glob", "Glob", root, map[string]any{"pattern": "src/../*"}},
		{"traversing grep glob", "Grep", root, map[string]any{"pattern": "TODO", "glob": "../*"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := observeNativeSearch(context.Background(), nativeSearchRequest(t, tc.tool, tc.cwd, tc.input)); err == nil {
				t.Fatal("unverified search accepted")
			}
		})
	}
}

func TestNativeSearchSymlinkAndParentOrder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires symlink privilege")
	}
	enableHookForTest(t)
	root := t.TempDir()
	searchFile(t, filepath.Join(root, "real", ".git", "hooks", "fixture"))
	searchFile(t, filepath.Join(root, "real", "nested", "ordinary"))
	searchFile(t, filepath.Join(root, "plain", "fixture"))
	if err := os.Symlink(filepath.Join(root, "real", "nested"), filepath.Join(root, "plain", "link")); err != nil {
		t.Fatal(err)
	}
	// Preserve the symlink/parent order instead of cleaning the input first.
	req := nativeSearchRequest(t, "Grep", root, map[string]any{"pattern": "TODO", "path": "plain/link/../.git/hooks/fixture"})
	obs, err := observeNativeSearch(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if obs.result.Decision != core.DecisionBlocked {
		t.Fatalf("protected alias not blocked: %s", obs.result.Decision)
	}
	req = nativeSearchRequest(t, "Glob", filepath.Join(root, "plain"), map[string]any{"pattern": "**/*"})
	obs, err = observeNativeSearch(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if obs.result.Decision != core.DecisionBlocked {
		t.Fatalf("directory containing unverified symlink not blocked: %s", obs.result.Decision)
	}
}

func TestNativeSearchScopeDriftInvalidatesOnceKey(t *testing.T) {
	enableHookForTest(t)
	root := t.TempDir()
	searchFile(t, filepath.Join(root, "ordinary.go"))
	req := nativeSearchRequest(t, "Glob", root, map[string]any{"pattern": "*.go"})
	snap, err := runtimepolicy.Load(true)
	if err != nil {
		t.Fatal(err)
	}
	obs, err := observeNativeSearch(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	auth := nativeSearchAuthorization(snap, req, obs)
	if !core.IsScopedApprovalKey(auth.key) {
		t.Fatal("broad search authorization is reusable or missing")
	}
	other := req
	other.ToolUseID = "different-call"
	if nativeSearchAuthorization(snap, other, obs).key == auth.key {
		t.Fatal("different call shares key")
	}
	other = req
	other.SessionID = ""
	if nativeSearchAuthorization(snap, other, obs).key != "" {
		t.Fatal("unknown session can receive grant")
	}
	searchFile(t, filepath.Join(root, "another.go"))
	fresh, err := observeNativeSearch(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyAuthorization(auth, nativeSearchAuthorization(snap, req, fresh), fresh.result); err == nil {
		t.Fatal("changed directory inventory accepted")
	}
}

func TestNativeSearchEntryCap(t *testing.T) {
	root := t.TempDir()
	for i := 0; i <= maxNativeSearchEntries; i++ {
		searchFile(t, filepath.Join(root, fmt.Sprintf("fixture-%04d", i)))
	}
	obs, err := observeNativeSearch(context.Background(), nativeSearchRequest(t, "Glob", root, map[string]any{"pattern": "*"}))
	if err != nil {
		t.Fatal(err)
	}
	if obs.result.Decision != core.DecisionBlocked {
		t.Fatalf("unbounded directory accepted: %s", obs.result.Decision)
	}
}

func TestNativeSearchHookEntryPoint(t *testing.T) {
	enableHookForTest(t)
	root := t.TempDir()
	searchFile(t, filepath.Join(root, "ordinary.go"))
	searchFile(t, filepath.Join(root, ".git", "hooks", "fixture"))
	for _, tc := range []struct {
		tool, path string
		want       int
	}{{"Grep", "ordinary.go", 0}, {"Grep", ".git/hooks/fixture", 2}, {"Glob", ".", 2}} {
		req := nativeSearchRequest(t, tc.tool, root, map[string]any{"pattern": "*", "path": tc.path})
		payload, err := json.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		if got := RunHook(strings.NewReader(string(payload)), &stderr); got != tc.want {
			t.Fatalf("%s %s: got %d want %d: %s", tc.tool, tc.path, got, tc.want, stderr.String())
		}
	}
}

func TestNativeSearchSignedApprovalAndHistoryPrivacy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("interactive hook approval unavailable on Windows")
	}
	database, mgr := c1Runtime(t)
	old := hookTimeout
	hookTimeout = 5 * time.Second
	t.Cleanup(func() { hookTimeout = old })
	root := t.TempDir()
	searchFile(t, filepath.Join(root, "ordinary.go"))
	req := nativeSearchRequest(t, "Grep", root, map[string]any{"pattern": "private-fixture-query", "path": "."})
	payload, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	launch := func() <-chan int {
		out := make(chan int, 1)
		go func() { out <- RunHook(strings.NewReader(string(payload)), io.Discard) }()
		return out
	}
	out := launch()
	pending := c1Pending(t, database, 2*time.Second)
	if !core.IsScopedApprovalKey(pending.DecisionKey) || pending.ActionKind != "native_file" || !strings.Contains(pending.Command, "private-fixture-query") {
		t.Fatalf("incorrect signed pending request: %#v", pending)
	}
	if err := mgr.CreatePendingApproval(pending, "APPROVAL", "forever"); err == nil {
		t.Fatal("broad search accepted reusable grant")
	}
	c1Grant(t, mgr, pending, "once")
	if <-out != 0 {
		t.Fatal("verified one-use search rejected")
	}
	for _, ev := range mustNativeSearchEvents(t, database) {
		if strings.Contains(ev.Command, "private-fixture-query") {
			t.Fatal("raw search pattern retained in history")
		}
	}
	out = launch()
	pending = c1Pending(t, database, 2*time.Second)
	searchFile(t, filepath.Join(root, "added.go"))
	c1Grant(t, mgr, pending, "once")
	if <-out == 0 {
		t.Fatal("changed search inventory authorized")
	}
}

func mustNativeSearchEvents(t *testing.T, database *db.DB) []db.EventRecord {
	t.Helper()
	events, err := database.ListEvents(&db.EventFilter{Source: "hook", Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(events) == 0 {
		t.Fatal("search response missing from history")
	}
	return events
}

func TestNativeSearchModesAndMalformedPayload(t *testing.T) {
	root := t.TempDir()
	searchFile(t, filepath.Join(root, ".git", "hooks", "fixture"))
	req := nativeSearchRequest(t, "Glob", root, map[string]any{"pattern": "*"})
	payload, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	withFuseHome(t)
	if RunHook(strings.NewReader(string(payload)), io.Discard) != 0 {
		t.Fatal("disabled search not passed through")
	}
	enableDryRunForTest(t)
	if RunHook(strings.NewReader(string(payload)), io.Discard) != 0 {
		t.Fatal("dry-run classified search not passed through")
	}
	if RunHook(strings.NewReader(`{"tool_name":"Glob","tool_input":{"path":null,"pattern":"*"}}`), io.Discard) != 2 {
		t.Fatal("malformed dry-run search did not fail closed")
	}
}

func TestNativeSearchDocumentedGrepOptions(t *testing.T) {
	root := t.TempDir()
	searchFile(t, filepath.Join(root, "fixture.txt"))
	input := map[string]any{"pattern": "TODO", "path": "fixture.txt", "glob": "*.txt", "type": "txt", "output_mode": "content", "-n": true, "-A": 2, "-B": 2, "-C": 2, "context": 2, "-o": false, "head_limit": nil, "offset": 0, "multiline": true, "-i": true}
	obs, err := observeNativeSearch(context.Background(), nativeSearchRequest(t, "Grep", root, input))
	if err != nil || obs.result.Decision != core.DecisionSafe {
		t.Fatalf("documented options rejected: %v", err)
	}
	for _, tc := range []struct {
		key   string
		value any
	}{{"glob", "{foo,../bar}"}, {"-A", 1.5}, {"-A", "2"}, {"-i", "true"}, {"output_mode", "unknown"}, {"path", "~/fixture.txt"}, {"path", "$HOME/fixture.txt"}, {"path", "fixture.txt:stream"}, {"path", "\\fixture.txt"}, {"pattern", "--fixture"}} {
		altered := make(map[string]any, len(input))
		for k, v := range input {
			altered[k] = v
		}
		altered[tc.key] = tc.value
		if _, err := observeNativeSearch(context.Background(), nativeSearchRequest(t, "Grep", root, altered)); err == nil {
			t.Fatalf("unverified %s accepted", tc.key)
		}
	}
}

func TestNativeSearchProtectsAliasedFuseHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires symlink privilege")
	}
	root := t.TempDir()
	realHome := filepath.Join(root, "real", "state")
	searchFile(t, filepath.Join(realHome, "fixture"))
	alias := filepath.Join(root, "agent-data")
	if err := os.Symlink(realHome, alias); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FUSE_HOME", alias)
	obs, err := observeNativeSearch(context.Background(), nativeSearchRequest(t, "Grep", root, map[string]any{"pattern": "TODO", "path": filepath.Join(realHome, "fixture")}))
	if err != nil {
		t.Fatal(err)
	}
	if obs.result.Decision != core.DecisionBlocked {
		t.Fatalf("resolved Fuse state target not protected: %s", obs.result.Decision)
	}
}

func TestNativeSearchRejectsMissingIdentityAndInvalidTargets(t *testing.T) {
	enableHookForTest(t)
	root := t.TempDir()
	searchFile(t, filepath.Join(root, "fixture.txt"))
	req := nativeSearchRequest(t, "Glob", root, map[string]any{"pattern": "*"})
	req.ToolUseID = ""
	payload, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if RunHook(strings.NewReader(string(payload)), io.Discard) != 2 {
		t.Fatal("broad search with no call ID allowed")
	}
	req = nativeSearchRequest(t, "Glob", root, map[string]any{"pattern": "*", "path": "fixture.txt"})
	if _, err := observeNativeSearch(context.Background(), req); err == nil {
		t.Fatal("Glob over regular file accepted")
	}
	req.ToolInput = json.RawMessage(`[]`)
	if _, err := observeNativeSearch(context.Background(), req); err == nil {
		t.Fatal("nonobject search input accepted")
	}
}

// Windows DirEntry.Info can return data cached during enumeration, even when
// the path has since disappeared. Model that contract on every test host.
type cachedSearchEntry struct {
	os.DirEntry
	metadata os.FileInfo
}

func (e cachedSearchEntry) Info() (os.FileInfo, error) { return e.metadata, nil }

func TestNativeSearchInventoryRejectsChangedAndMissingEntries(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "dir")
	searchFile(t, filepath.Join(dir, "fixture"))
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	cached, err := entries[0].Info()
	if err != nil {
		t.Fatal(err)
	}
	inv := searchInventory{cwd: root}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := inv.scan(canceled, searchDirectoryEntry{path: dir, info: info}); err == nil {
		t.Fatal("canceled directory inventory accepted")
	}
	if err := os.Remove(filepath.Join(dir, "fixture")); err != nil {
		t.Fatal(err)
	}
	if err := inv.visit(context.Background(), searchDirectoryEntry{path: dir, info: info}, cachedSearchEntry{DirEntry: entries[0], metadata: cached}); err == nil {
		t.Fatal("removed candidate accepted")
	}
	if err := os.Rename(dir, dir+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := inv.scan(context.Background(), searchDirectoryEntry{path: dir, info: info}); err == nil {
		t.Fatal("missing directory accepted")
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := inv.scan(context.Background(), searchDirectoryEntry{path: dir, info: info}); err == nil {
		t.Fatal("replacement directory accepted")
	}
}

func TestNativeSearchApprovalRejectsChangedModeOrRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("interactive hook approval unavailable on Windows")
	}
	for _, kind := range []string{"mode", "root"} {
		t.Run(kind, func(t *testing.T) {
			database, mgr := c1Runtime(t)
			old := hookTimeout
			hookTimeout = 5 * time.Second
			t.Cleanup(func() { hookTimeout = old })
			root := filepath.Join(t.TempDir(), "scope")
			searchFile(t, filepath.Join(root, "fixture"))
			req := nativeSearchRequest(t, "Glob", root, map[string]any{"pattern": "*"})
			payload, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			out := make(chan int, 1)
			go func() { out <- RunHook(strings.NewReader(string(payload)), io.Discard) }()
			pending := c1Pending(t, database, 2*time.Second)
			if kind == "mode" {
				if err := os.Remove(config.EnabledMarkerPath()); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.Rename(root, root+"-old"); err != nil {
					t.Fatal(err)
				}
				searchFile(t, filepath.Join(root, "fixture"))
			}
			c1Grant(t, mgr, pending, "once")
			if <-out == 0 {
				t.Fatal("changed search context authorized")
			}
		})
	}
}
