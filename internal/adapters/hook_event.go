package adapters

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/runtimepolicy"
)

const skillShellEvent = "PreSkillShellCommand"

// Legacy tool callbacks may omit an event name, but a provided name must
// identify a supported before-execution event.
func validateHookEvent(fields map[string]interface{}, req HookRequest) error {
	if event, present := fields["hook_event_name"]; present {
		if _, ok := event.(string); !ok || (req.HookEventName != "PreToolUse" && req.HookEventName != skillShellEvent) {
			return fmt.Errorf("unsupported or invalid hook event")
		}
	}
	if req.ToolName == "PowerShell" {
		return fmt.Errorf("PowerShell classification is not supported")
	}
	if req.HookEventName != skillShellEvent {
		return nil
	}
	if req.ToolName != "Bash" || strings.TrimSpace(req.ToolUseID) == "" {
		return fmt.Errorf("invalid injected skill command envelope")
	}
	return nil
}

// A skill callback accepts a veto, not an interactive approval decision.
// Do not consume a grant intended for a normal Bash tool invocation.
func handleBashApproval(ctx context.Context, stderr io.Writer, input hookApprovalInput, snapshot runtimepolicy.Snapshot, structural core.Decision) int {
	if input.req.HookEventName != skillShellEvent {
		return handleApproval(ctx, stderr, input)
	}
	const reason = "injected skill command requires approval; run it as a normal tool call for review"
	fmt.Fprintf(stderr, "fuse:POLICY_BLOCK STOP. %s.\n", reason)
	input.result.Reason = reason
	logHookEventWithVerdict(input.req.SessionID, input.raw, input.req.Cwd, input.result, structural, core.DecisionBlocked, snapshot, input.verdict)
	return 2
}
