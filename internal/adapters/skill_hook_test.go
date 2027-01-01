package adapters

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
	"github.com/php-workx/fuse/internal/runtimepolicy"
)

func skillEnvelope(t *testing.T, event, tool, command, cwd string) string {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"hook_event_name": event, "tool_name": tool, "tool_input": map[string]string{"command": command},
		"session_id": "skill-fixture", "cwd": cwd, "tool_use_id": "skill-call-fixture",
		"command_name": "fixture-skill", "command_source": "userSettings", "invoked_by": "user",
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(payload)
}

func TestSkillHookEnvelope(t *testing.T) {
	enableHookForTest(t)
	cwd := t.TempDir()
	cases := []struct {
		name, event, tool, command string
		want                       int
	}{
		{"safe bash", "PreSkillShellCommand", "Bash", "pwd", 0},
		{"blocked bash", "PreSkillShellCommand", "Bash", "rm -rf /", 2},
		{"unsupported powershell", "PreSkillShellCommand", "PowerShell", "Get-Location", 2},
		{"unexpected tool", "PreSkillShellCommand", "Glob", "pwd", 2},
		{"wrong event", "PostToolUse", "Bash", "pwd", 2},
		{"normal pre-tool use", "PreToolUse", "Bash", "pwd", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stderr bytes.Buffer
			if got := RunHook(strings.NewReader(skillEnvelope(t, tc.event, tc.tool, tc.command, cwd)), &stderr); got != tc.want {
				t.Fatalf("exit %d, want %d; %s", got, tc.want, stderr.String())
			}
		})
	}
}

func TestSkillHookRejectsAmbiguousEnvelope(t *testing.T) {
	enableHookForTest(t)
	valid := skillEnvelope(t, "PreSkillShellCommand", "Bash", "pwd", t.TempDir())
	for _, raw := range []string{
		strings.Replace(valid, `"hook_event_name"`, `"Hook_Event_Name"`, 1),
		strings.Replace(valid, `"hook_event_name":"PreSkillShellCommand"`, `"hook_event_name":null`, 1),
		strings.Replace(valid, `"tool_use_id":"skill-call-fixture"`, `"tool_use_id":""`, 1),
		strings.Replace(valid, `"tool_use_id":"skill-call-fixture"`, `"tool_use_id":123`, 1),
	} {
		var stderr bytes.Buffer
		if got := RunHook(strings.NewReader(raw), &stderr); got != 2 {
			t.Fatalf("malformed envelope allowed: %s", raw)
		}
	}
}

// An injected command cannot use a normal Bash tool-call grant or initiate an
// approval dialog that the host's skill hook cannot represent.
func TestSkillHookDoesNotConsumeOrdinaryBashGrant(t *testing.T) {
	enableHookForTest(t)
	writeProfileConfigForBehaviorTest(t, profileConfigContents(config.ProfileStrict, "53s"))
	cwd := t.TempDir()
	cmd := "NODE_OPTIONS=--require=./hook.js /bin/pwd"
	req := core.ShellRequest{RawCommand: cmd, Cwd: cwd, Source: "hook", SessionID: "skill-fixture"}
	snapshot, err := runtimepolicy.Load(true)
	if err != nil {
		t.Fatal(err)
	}
	result, err := core.Classify(req, snapshot.Evaluator)
	if err != nil {
		t.Fatal(err)
	}
	if result.Decision != core.DecisionApproval {
		t.Fatalf("fixture classification = %s", result.Decision)
	}
	database, err := db.OpenDB(config.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	secret, err := db.EnsureSecret(config.SecretPath())
	if err != nil {
		t.Fatal(err)
	}
	manager, err := approve.NewManager(database, secret)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.CreateApproval(shellAuthorization(snapshot, req, result).key, string(core.DecisionApproval), "once", req.SessionID); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if got := RunHook(strings.NewReader(skillEnvelope(t, "PreSkillShellCommand", "Bash", cmd, cwd)), &stderr); got != 2 || !strings.Contains(stderr.String(), "skill") {
		t.Fatalf("skill request: got %d, stderr %s", got, stderr.String())
	}
	stderr.Reset()
	if got := RunHook(strings.NewReader(skillEnvelope(t, "PreToolUse", "Bash", cmd, cwd)), &stderr); got != 0 {
		t.Fatalf("normal Bash grant no longer available, exit %d: %s", got, stderr.String())
	}
}
