package adapters

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/db"
)

func TestHookPersistsStructuralEvidenceAndPolicySource(t *testing.T) {
	withFuseHome(t)
	enableDryRunForTest(t)
	payload := `{"tool_name":"Bash","tool_input":{"command":"\"$FUSE_SYNTHETIC_EXECUTABLE\""},"session_id":"synthetic","cwd":"/tmp"}`
	if code := RunHook(strings.NewReader(payload), io.Discard); code != 0 {
		t.Fatalf("dry-run code %d", code)
	}
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	events, err := database.ListEvents(&db.EventFilter{Limit: 1})
	if err != nil || len(events) != 1 {
		t.Fatalf("events=%v err=%v", events, err)
	}
	raw, err := json.Marshal(events[0])
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]any{"analysis_status": "incomplete", "minimum_decision": "APPROVAL", "decision": "APPROVAL", "effective_decision": "APPROVAL", "structural_decision": "APPROVAL", "policy_state": "default"} {
		if got[key] != want {
			t.Errorf("%s=%v want %v", key, got[key], want)
		}
	}
	if !strings.Contains(string(raw), "dynamic_executable") {
		t.Fatal("missing reason code")
	}
}

func TestHookPersistsPrimaryAndLKGSource(t *testing.T) {
	withFuseHome(t)
	enableDryRunForTest(t)
	payload := `{"tool_name":"Bash","tool_input":{"command":"echo sample"},"session_id":"synthetic","cwd":"/tmp"}`
	for _, body := range []string{"rules: []\n", "{broken"} {
		if err := os.WriteFile(config.PolicyPath(), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if code := RunHook(strings.NewReader(payload), io.Discard); code != 0 {
			t.Fatalf("hook code %d", code)
		}
	}
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	events, err := database.ListEventsForReplay(0)
	if err != nil || len(events) != 2 {
		t.Fatalf("events=%v err=%v", events, err)
	}
	if events[0].PolicyState != "primary" || events[1].PolicyState != "last_known_good" {
		t.Fatalf("policy states %s %s", events[0].PolicyState, events[1].PolicyState)
	}
}

func TestMCPProxyPersistsClassificationWithoutArguments(t *testing.T) {
	withFuseHome(t)
	msg := jsonRPCMessage{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]interface{}{"name": "list_items", "arguments": map[string]interface{}{"query": "synthetic-private-argument"}}}
	allowed, _, err := interceptToolCall(context.Background(), msg, true)
	if err != nil || !allowed {
		t.Fatalf("dry-run decision: %v %v", allowed, err)
	}
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	events, err := database.ListEvents(&db.EventFilter{Source: "mcp-proxy", Limit: 1})
	if err != nil || len(events) != 1 {
		t.Fatalf("events=%v err=%v", events, err)
	}
	raw, err := json.Marshal(events[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "synthetic-private-argument") || events[0].PolicyState != "default" || events[0].AnalysisStatus == "unknown" {
		t.Fatalf("bad proxy diagnostic: %s", raw)
	}
}
