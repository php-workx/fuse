package tui

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/php-workx/fuse/internal/approve"
	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
)

func ptr(s string) *string { return &s }

func TestApprovalStatus_Consumed(t *testing.T) {
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC)
	a := &db.Approval{ConsumedAt: ptr("2026-03-20T10:00:00Z"), ExpiresAt: ptr("2026-03-19T10:00:00Z")}
	status, _ := approvalStatus(a, now)
	if status != "CONSUMED" {
		t.Errorf("consumed+expired: got %q, want CONSUMED (precedence)", status)
	}
}

func TestApprovalStatus_Expired(t *testing.T) {
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC)
	a := &db.Approval{ExpiresAt: ptr("2026-03-20T10:00:00Z")}
	status, _ := approvalStatus(a, now)
	if status != "EXPIRED" {
		t.Errorf("expired: got %q, want EXPIRED", status)
	}
}

func TestApprovalStatus_Pending(t *testing.T) {
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC)
	a := &db.Approval{ExpiresAt: ptr("2026-03-21T10:00:00Z")}
	status, _ := approvalStatus(a, now)
	if status != "PENDING" {
		t.Errorf("pending: got %q, want PENDING", status)
	}
}

func TestApprovalStatus_NilExpires(t *testing.T) {
	now := time.Date(2026, 3, 20, 12, 0, 0, 0, time.UTC)
	a := &db.Approval{}
	status, _ := approvalStatus(a, now)
	if status != "PENDING" {
		t.Errorf("nil expires: got %q, want PENDING", status)
	}
}

func TestApprovalsView_PendingRequestDisplayed(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.width = 80
	m.height = 40
	m.SetPending([]db.PendingRequest{
		{
			ID:          "req-1",
			DecisionKey: "key-1",
			Command:     "terraform destroy",
			Reason:      "IaC rule",
			Source:      "hook",
			SessionID:   "sess-1",
			CreatedAt:   time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		},
	})

	view := m.View()
	stripped := sanitize(view)

	if !containsStr(stripped, "terraform destroy") {
		t.Errorf("view should show pending command, got:\n%s", stripped)
	}
	if !containsStr(stripped, "hook") {
		t.Errorf("view should show source 'hook', got:\n%s", stripped)
	}
}

func TestApprovalsView_EmptyState(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.width = 80
	m.height = 40

	view := m.View()
	stripped := sanitize(view)

	if !containsStr(stripped, "No pending requests") {
		t.Errorf("expected 'No pending requests', got:\n%s", stripped)
	}
	if !containsStr(stripped, "No approvals yet") {
		t.Errorf("expected 'No approvals yet', got:\n%s", stripped)
	}
}

func TestApprovalsView_MoveCursor(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.SetPending([]db.PendingRequest{
		{ID: "r1", Command: "cmd1", Source: "hook", CreatedAt: "2026-03-20T12:00:00Z"},
		{ID: "r2", Command: "cmd2", Source: "hook", CreatedAt: "2026-03-20T12:01:00Z"},
	})

	m.focus = focusPending
	m.moveCursor(1)
	if m.pendingIdx != 1 {
		t.Errorf("pendingIdx = %d, want 1", m.pendingIdx)
	}
	m.moveCursor(1) // clamp
	if m.pendingIdx != 1 {
		t.Errorf("pendingIdx = %d, want 1 (clamped)", m.pendingIdx)
	}
	m.moveCursor(-5) // clamp to 0
	if m.pendingIdx != 0 {
		t.Errorf("pendingIdx = %d, want 0", m.pendingIdx)
	}
}

func TestApprovalsView_DetailPanelToggle(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.width = 80
	m.height = 40
	m.focus = focusHistory
	m.SetData([]db.Approval{
		{
			ID: "a1", DecisionKey: "key-1", Decision: "APPROVAL",
			Scope: "session", SessionID: "sess-1",
			CreatedAt: "2026-03-20T12:00:00Z",
			HMAC:      "hmac-test-value",
		},
	})

	// Press Enter — should open detail panel.
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.showDetail {
		t.Fatal("expected showDetail=true after Enter")
	}

	// Detail panel should contain approval fields.
	view := m.View()
	if !containsStr(view, "Approval Detail") {
		t.Error("detail panel should show 'Approval Detail' header")
	}
	if !containsStr(view, "key-1") {
		t.Error("detail panel should show decision key")
	}
	if !containsStr(view, "session") {
		t.Error("detail panel should show scope")
	}

	// Press Escape — should close detail panel.
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.showDetail {
		t.Fatal("expected showDetail=false after Escape")
	}
}

func TestApprovalsView_DetailPanelEmptyHistory(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.width = 80
	m.height = 40
	m.focus = focusHistory
	// Empty history.

	// Press Enter with no history items — should not open detail.
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.showDetail {
		t.Error("should not open detail panel with empty history")
	}
}

func makeKeyMsg(code rune) tea.KeyMsg {
	return tea.KeyPressMsg{Code: code}
}

func TestApprovalsView_ApproveScopeSelection(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.width = 80
	m.height = 40
	m.focus = focusPending
	m.SetPending([]db.PendingRequest{
		{ID: "r1", DecisionKey: "k1", Command: "cmd1", Source: "hook", CreatedAt: "2026-03-20T12:00:00Z"},
	})

	// Press 'a' — should enter scope selection mode.
	m, _ = m.Update(makeKeyMsg('a'))
	if !m.scopeSelect {
		t.Fatal("expected scopeSelect=true after pressing 'a'")
	}

	// Press Escape — should cancel scope selection.
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.scopeSelect {
		t.Fatal("expected scopeSelect=false after Escape")
	}

	// Press 'a' again, then 'o' for once scope.
	m, _ = m.Update(makeKeyMsg('a'))
	if !m.scopeSelect {
		t.Fatal("expected scopeSelect=true after second 'a'")
	}
	m, _ = m.Update(makeKeyMsg('o'))
	if m.scopeSelect {
		t.Fatal("expected scopeSelect=false after scope key")
	}
}

func TestApprovalsView_DenyPendingRequest(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.width = 80
	m.height = 40
	m.focus = focusPending
	m.SetPending([]db.PendingRequest{
		{ID: "r1", DecisionKey: "k1", Command: "cmd1", Source: "hook", CreatedAt: "2026-03-20T12:00:00Z"},
	})

	// Press 'd' — should produce a command (denyCmd).
	_, cmd := m.Update(makeKeyMsg('d'))
	if cmd == nil {
		t.Error("expected non-nil cmd after pressing 'd' on pending request")
	}
}

func TestApprovalsView_ApproveCmdLogsProfileAndStructuralDecision(t *testing.T) {
	fuseHome := t.TempDir()
	t.Setenv("FUSE_HOME", fuseHome)
	if err := config.EnsureDirectories(); err != nil {
		t.Fatalf("EnsureDirectories: %v", err)
	}
	if err := os.WriteFile(config.ConfigPath(), []byte("profile: strict\n"), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	d := openTestDB(t)
	mgr, err := approve.NewManager(d, []byte("01234567890123456789012345678901"))
	if err != nil {
		t.Fatal(err)
	}
	req, err := mgr.QueueApprovalRequest(context.Background(), approve.ApprovalRequest{DecisionKey: "key-1", Command: "terraform destroy", Reason: "dangerous operation", Source: "hook", SessionID: "sess-1"})
	if err != nil {
		t.Fatal(err)
	}

	m := NewApprovalsModel(d, []byte("01234567890123456789012345678901"))
	m.SetPending([]db.PendingRequest{req})

	cmd := m.approveCmd("once")
	if cmd == nil {
		t.Fatal("approveCmd returned nil")
	}
	msg := cmd()
	result, ok := msg.(approveResultMsg)
	if !ok {
		t.Fatalf("approveCmd returned %T, want approveResultMsg", msg)
	}
	if result.err != nil {
		t.Fatalf("approveCmd error: %v", result.err)
	}

	events, err := d.ListEvents(&db.EventFilter{Limit: 10})
	if err != nil {
		t.Fatalf("ListEvents: %v", err)
	}
	if len(events) == 0 {
		t.Fatal("expected at least one event")
	}
	event := events[0]
	if event.Profile != config.ProfileStrict {
		t.Fatalf("Profile = %q, want %q", event.Profile, config.ProfileStrict)
	}
	if event.StructuralDecision != "APPROVAL" {
		t.Fatalf("StructuralDecision = %q, want APPROVAL", event.StructuralDecision)
	}
	if event.Decision != "APPROVAL" {
		t.Fatalf("Decision = %q, want APPROVAL", event.Decision)
	}
}

func TestCurrentProfile_ConfigLoadErrorReturnsEmpty(t *testing.T) {
	fuseHome := t.TempDir()
	t.Setenv("FUSE_HOME", fuseHome)
	if err := config.EnsureDirectories(); err != nil {
		t.Fatalf("EnsureDirectories: %v", err)
	}
	if err := os.WriteFile(config.ConfigPath(), []byte("profile: [\n"), 0o644); err != nil {
		t.Fatalf("write invalid config: %v", err)
	}

	if got := currentProfile(); got != "" {
		t.Fatalf("currentProfile() = %q, want empty on config load error", got)
	}
}

func TestApprovalsView_RevokeConfirmation(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.width = 80
	m.height = 40
	m.focus = focusHistory
	m.SetData([]db.Approval{
		{ID: "a1", DecisionKey: "k1", Decision: "APPROVAL", Scope: "once", CreatedAt: "2026-03-20T12:00:00Z"},
	})

	// Press 'x' (revoke key) — should enter confirmation mode.
	m, _ = m.Update(makeKeyMsg('x'))
	if m.confirming != "delete" {
		t.Errorf("expected confirming='delete', got %q", m.confirming)
	}

	// Press 'n' — should cancel.
	m, _ = m.Update(makeKeyMsg('n'))
	if m.confirming != "" {
		t.Errorf("expected confirming='', got %q", m.confirming)
	}
}

func TestApprovalsView_PurgeConfirmation(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.width = 80
	m.height = 40

	// Press 'X' — should enter purge confirmation.
	m, _ = m.Update(makeKeyMsg('X'))
	if m.confirming != "purge" {
		t.Errorf("expected confirming='purge', got %q", m.confirming)
	}

	// Press 'y' — should clear confirming and execute purge.
	m, cmd := m.Update(makeKeyMsg('y'))
	if m.confirming != "" {
		t.Errorf("expected confirming cleared after 'y', got %q", m.confirming)
	}
	// cmd may be nil since database is nil, but confirming should be cleared.
	_ = cmd
}

func TestApprovalsView_ViewPersistsHistoryOffset(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.width = 80
	m.height = 12
	m.focus = focusHistory

	approvals := make([]db.Approval, 0, 10)
	for i := 0; i < 10; i++ {
		approvals = append(approvals, db.Approval{
			ID:          fmt.Sprintf("a%d", i),
			DecisionKey: fmt.Sprintf("key-%d", i),
			Decision:    "APPROVAL",
			Scope:       "once",
			CreatedAt:   fmt.Sprintf("2026-03-20T12:%02d:00Z", i),
		})
	}
	m.SetData(approvals)
	m.historyIdx = len(approvals) - 1

	_ = m.View()

	if m.histOffset == 0 {
		t.Fatal("expected View to persist a non-zero history offset for the selected row")
	}
	if m.histOffset > m.historyIdx {
		t.Fatalf("histOffset = %d, want <= historyIdx %d", m.histOffset, m.historyIdx)
	}
}

func TestApprovalsView_ApproveEmptyListNoOp(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.width = 80
	m.height = 40
	m.focus = focusPending
	// Empty pending list.

	// Press 'a' — should NOT enter scope selection (no pending items).
	m, _ = m.Update(makeKeyMsg('a'))
	if m.scopeSelect {
		t.Error("expected scopeSelect=false with empty pending list")
	}
}

func TestApprovalsView_DenyEmptyListNoOp(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.width = 80
	m.height = 40
	m.focus = focusPending

	// Press 'd' with empty list — should return nil cmd.
	_, cmd := m.Update(makeKeyMsg('d'))
	if cmd != nil {
		t.Error("expected nil cmd when denying with empty pending list")
	}
}

func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// --- FilterInfo tests ---

func TestApprovalsFilterInfo_WithStatusMsg(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.statusMsg = "Approved (once)"
	got := m.FilterInfo()
	if got != " Approved (once)" {
		t.Errorf("FilterInfo with status: got %q, want %q", got, " Approved (once)")
	}
}

func TestApprovalsFilterInfo_FocusPending(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.focus = focusPending
	got := m.FilterInfo()
	if got != " [pending]" {
		t.Errorf("FilterInfo pending: got %q, want %q", got, " [pending]")
	}
}

func TestApprovalsFilterInfo_FocusHistory(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.focus = focusHistory
	got := m.FilterInfo()
	if got != " [history] x revoke · R repair invalid · X purge" {
		t.Errorf("FilterInfo history: got %q", got)
	}
}

// --- StatusMsg tests ---

func TestStatusMsg_GetAndClear(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.statusMsg = "Denied"
	got := m.StatusMsg()
	if got != "Denied" {
		t.Errorf("StatusMsg first call: got %q, want %q", got, "Denied")
	}
	got = m.StatusMsg()
	if got != "" {
		t.Errorf("StatusMsg second call: got %q, want empty", got)
	}
}

func TestStatusMsg_EmptyInitially(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	got := m.StatusMsg()
	if got != "" {
		t.Errorf("StatusMsg initial: got %q, want empty", got)
	}
}

// --- handleActionResult tests ---

func TestHandleActionResult_ApproveSuccess(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.handleActionResult(approveResultMsg{scope: "session", err: nil})
	if m.statusMsg != "Approved (session)" {
		t.Errorf("approve success: got %q, want %q", m.statusMsg, "Approved (session)")
	}
}

func TestHandleActionResult_ApproveError(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.handleActionResult(approveResultMsg{err: errTest})
	if !containsStr(m.statusMsg, "Error:") {
		t.Errorf("approve error: got %q, want Error prefix", m.statusMsg)
	}
}

func TestHandleActionResult_DenySuccess(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.handleActionResult(denyResultMsg{err: nil})
	if m.statusMsg != "Denied" {
		t.Errorf("deny success: got %q, want %q", m.statusMsg, "Denied")
	}
}

func TestHandleActionResult_DeleteSuccess(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.handleActionResult(deleteResultMsg{err: nil})
	if m.statusMsg != "Revoked" {
		t.Errorf("delete success: got %q, want %q", m.statusMsg, "Revoked")
	}
}

func TestHandleActionResult_PurgeSuccess(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.handleActionResult(purgeResultMsg{deleted: 5, err: nil})
	if m.statusMsg != "Purged 5" {
		t.Errorf("purge success: got %q, want %q", m.statusMsg, "Purged 5")
	}
}

func TestHandleActionResult_PurgeError(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.handleActionResult(purgeResultMsg{err: errTest})
	if !containsStr(m.statusMsg, "Error:") {
		t.Errorf("purge error: got %q, want Error prefix", m.statusMsg)
	}
}

var errTest = fmt.Errorf("test error")

// --- moveCursor history tests ---

func TestApprovalsMoveCursor_History(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.focus = focusHistory
	m.SetData([]db.Approval{
		{ID: "a1", DecisionKey: "k1", CreatedAt: "2026-03-20T12:00:00Z"},
		{ID: "a2", DecisionKey: "k2", CreatedAt: "2026-03-20T12:01:00Z"},
		{ID: "a3", DecisionKey: "k3", CreatedAt: "2026-03-20T12:02:00Z"},
	})

	m.moveCursor(1)
	if m.historyIdx != 1 {
		t.Errorf("historyIdx = %d, want 1", m.historyIdx)
	}
	m.moveCursor(1)
	if m.historyIdx != 2 {
		t.Errorf("historyIdx = %d, want 2", m.historyIdx)
	}
	m.moveCursor(1) // clamp at end
	if m.historyIdx != 2 {
		t.Errorf("historyIdx = %d, want 2 (clamped)", m.historyIdx)
	}
	m.moveCursor(-10) // clamp at start
	if m.historyIdx != 0 {
		t.Errorf("historyIdx = %d, want 0", m.historyIdx)
	}
}

func TestApprovalsMoveCursor_HistoryEmpty(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.focus = focusHistory
	// No approvals set.
	m.moveCursor(1) // should not panic
	if m.historyIdx != 0 {
		t.Errorf("historyIdx on empty: got %d, want 0", m.historyIdx)
	}
}

// --- parseTime tests ---

func TestParseTime_ValidWithMillis(t *testing.T) {
	got := parseTime("2026-03-20T14:30:00.123Z")
	if got.Year() != 2026 || got.Month() != 3 || got.Day() != 20 {
		t.Errorf("valid with millis: got %v", got)
	}
}

func TestParseTime_ValidWithoutMillis(t *testing.T) {
	got := parseTime("2026-03-20T14:30:00Z")
	if got.Year() != 2026 || got.Month() != 3 || got.Day() != 20 {
		t.Errorf("valid without millis: got %v", got)
	}
}

func TestParseTime_InvalidFormat(t *testing.T) {
	got := parseTime("not-a-date")
	// Should fall back to time.Now() — just verify it's recent.
	if time.Since(got) > time.Minute {
		t.Errorf("invalid format should return ~now, got %v", got)
	}
}

func TestParseTime_Empty(t *testing.T) {
	got := parseTime("")
	// Should fall back to time.Now().
	if time.Since(got) > time.Minute {
		t.Errorf("empty should return ~now, got %v", got)
	}
}

func TestApprovalsView_ScopedRequestOnlyOffersOnce(t *testing.T) {
	t.Setenv("FUSE_HOME", t.TempDir())
	database, err := db.OpenDB(filepath.Join(t.TempDir(), "approvals.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	secret := []byte("01234567890123456789012345678901")
	key := core.ScopedApprovalKey("old", "fixture", "workspace", "hook", "session")
	mgr, err := approve.NewManager(database, secret)
	if err != nil {
		t.Fatal(err)
	}
	req, err := mgr.QueueApprovalRequest(context.Background(), approve.ApprovalRequest{DecisionKey: key, Command: "fixture", Source: "hook", SessionID: "session"})
	if err != nil {
		t.Fatal(err)
	}
	m := NewApprovalsModel(database, secret)
	m.focus = focusPending
	m.SetPending([]db.PendingRequest{req})
	m, cmd := m.Update(makeKeyMsg('a'))
	if m.scopeSelect || cmd == nil {
		t.Fatal("unverified requests must skip scope picker and approve only once")
	}
	result, ok := cmd().(approveResultMsg)
	if !ok || result.err != nil {
		t.Fatalf("approval command failed: %+v", result)
	}
	for _, want := range []core.Decision{core.DecisionApproval, ""} {
		if got, err := mgr.ConsumePendingApproval(context.Background(), key, "session", req.ID); got != want || err != nil {
			t.Fatalf("consume %q %v want %q", got, err, want)
		}
	}
}

func TestScopedPendingRequestCannotCreateTwoGrants(t *testing.T) {
	t.Setenv("FUSE_HOME", t.TempDir())
	database, err := db.OpenDB(filepath.Join(t.TempDir(), "approvals.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	secret := []byte("01234567890123456789012345678901")
	key := core.ScopedApprovalKey("old", "fixture", "workspace", "hook", "session")
	mgr, err := approve.NewManager(database, secret)
	if err != nil {
		t.Fatal(err)
	}
	req, err := mgr.QueueApprovalRequest(context.Background(), approve.ApprovalRequest{DecisionKey: key, Command: "fixture", Source: "hook", SessionID: "session"})
	if err != nil {
		t.Fatal(err)
	}
	m := NewApprovalsModel(database, secret)
	m.focus = focusPending
	m.SetPending([]db.PendingRequest{req})
	// Two views have the same stale snapshot. Each tries to approve the pending request.
	updated, first := m.Update(makeKeyMsg('a'))
	if _, repeat := updated.Update(makeKeyMsg('a')); repeat != nil {
		t.Fatal("repeated scoped approval accepted before refresh")
	}
	if _, deny := updated.Update(makeKeyMsg('d')); deny != nil {
		t.Fatal("competing scoped denial accepted before refresh")
	}
	_, second := m.Update(makeKeyMsg('a'))
	if first == nil || second == nil {
		t.Fatal("expected commands from stale independent views")
	}
	one, ok := first().(approveResultMsg)
	if !ok || one.err != nil {
		t.Fatalf("first approval failed: %+v", one)
	}
	two, ok := second().(approveResultMsg)
	if !ok || two.err == nil {
		t.Fatalf("second stale approval accepted: %+v", two)
	}
	for _, want := range []core.Decision{core.DecisionApproval, ""} {
		if got, err := mgr.ConsumePendingApproval(context.Background(), key, "session", req.ID); got != want || err != nil {
			t.Fatalf("consume %q %v want %q", got, err, want)
		}
	}
}

func TestApprovalsView_ActualPendingContextAndDenial(t *testing.T) {
	database := openTestDB(t)
	key := []byte("01234567890123456789012345678901")
	mgr, err := approve.NewManager(database, key)
	if err != nil {
		t.Fatal(err)
	}
	req, err := mgr.QueueApprovalRequest(context.Background(), approve.ApprovalRequest{DecisionKey: "key", Command: "echo harmless", ActionKind: "shell", Cwd: "/fixture/project"})
	if err != nil {
		t.Fatal(err)
	}
	m := NewApprovalsModel(database, key)
	m.SetPending([]db.PendingRequest{req})
	m.focus = focusPending
	m.width = 120
	if view := m.View(); !strings.Contains(view, "shell") || !strings.Contains(view, "/fixture/project") {
		t.Fatal("actual target context missing")
	}
	m, cmd := m.Update(makeKeyMsg('a'))
	if cmd != nil || !m.scopeSelect {
		t.Fatal("scope selection unavailable")
	}
	m, cmd = m.Update(makeKeyMsg('s'))
	if cmd != nil || !strings.Contains(m.statusMsg, "Session scope unavailable") {
		t.Fatal("unknown session offered reusable session approval")
	}
	m.scopeSelect = false
	m, cmd = m.Update(makeKeyMsg('d'))
	if cmd == nil {
		t.Fatal("deny unavailable")
	}
	result, ok := cmd().(denyResultMsg)
	if !ok || result.err != nil {
		t.Fatalf("signed denial failed: %+v", result)
	}
	if got, err := mgr.ConsumePendingApproval(context.Background(), req.DecisionKey, req.SessionID, req.ID); got != core.DecisionBlocked || err != nil {
		t.Fatalf("signed denial not delivered: %s %v", got, err)
	}
	if status, _ := approvalStatus(&db.Approval{SignatureVersion: 1}, time.Now()); status != "STALE" {
		t.Fatalf("legacy status %s", status)
	}
}

func TestApprovalsView_PurgeRequiresValidManager(t *testing.T) {
	database := openTestDB(t)
	valid := NewApprovalsModel(database, []byte("01234567890123456789012345678901"))
	if got := valid.purgeCmd()().(purgeResultMsg); got.err != nil || got.deleted != 0 {
		t.Fatalf("valid empty purge: %+v", got)
	}
	invalid := NewApprovalsModel(database, []byte("bad"))
	if got := invalid.purgeCmd()().(purgeResultMsg); got.err == nil {
		t.Fatal("invalid signing key permitted purge")
	}
}

func TestApprovalsView_OnlyVerifiedShellRequestsBecomeRecommendations(t *testing.T) {
	t.Setenv("FUSE_HOME", t.TempDir())
	database := openTestDB(t)
	secret := []byte("01234567890123456789012345678901")
	mgr, err := approve.NewManager(database, secret)
	if err != nil {
		t.Fatal(err)
	}
	for i, action := range []string{"shell", "native_file", "mcp_tool", "", "unexpected-kind"} {
		command := fmt.Sprintf("synthetic-request-%d", i)
		req, err := mgr.QueueApprovalRequest(context.Background(), approve.ApprovalRequest{
			DecisionKey: command, Command: command, ActionKind: action, Source: "hook", SessionID: "session",
		})
		if err != nil {
			t.Fatal(err)
		}
		model := NewApprovalsModel(database, secret)
		model.SetPending([]db.PendingRequest{req})
		if result := model.approveCmd("once")().(approveResultMsg); result.err != nil {
			t.Fatal(result.err)
		}
	}
	req, err := mgr.QueueApprovalRequest(context.Background(), approve.ApprovalRequest{
		DecisionKey: "tampered", Command: "synthetic-tampered", ActionKind: "native_file",
	})
	if err != nil {
		t.Fatal(err)
	}
	req.ActionKind = "shell"
	model := NewApprovalsModel(database, secret)
	model.SetPending([]db.PendingRequest{req})
	if result := model.approveCmd("once")().(approveResultMsg); result.err == nil {
		t.Fatal("tampered signed action kind must not produce an approval")
	}
	recs, err := database.FrequentApprovals(1)
	if err != nil || len(recs) != 1 || recs[0].Command != "synthetic-request-0" || recs[0].Count != 1 {
		t.Fatalf("recommendations must reflect verified shell action kind: %+v, %v", recs, err)
	}
	events, err := database.ListEvents(&db.EventFilter{Limit: 10})
	if err != nil || len(events) != 5 {
		t.Fatalf("missing response events: %+v, %v", events, err)
	}
	expected := map[string]string{
		"synthetic-request-0": "approval-action:shell",
		"synthetic-request-1": "approval-action:native_file",
		"synthetic-request-2": "approval-action:mcp_tool",
		"synthetic-request-3": "approval-action:unknown",
		"synthetic-request-4": "approval-action:unknown",
	}
	for _, event := range events {
		if event.Metadata != expected[event.Command] || event.UserResponse != "approved_via_tui (scope: once)" || event.Source != "tui" {
			t.Fatalf("unexpected approval observation: %+v", event)
		}
	}
}

func TestApprovalsViewRejectsRevokeOnHistoricalGrants(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, grant := range []db.Approval{
		{ID: "consumed", ConsumedAt: ptr("2027-01-01T11:00:00Z")},
		{ID: "expired", ExpiresAt: ptr("2027-01-01T11:00:00Z")},
		{ID: "legacy", SignatureVersion: 1},
	} {
		t.Run(grant.ID, func(t *testing.T) {
			m := NewApprovalsModel(nil, nil)
			m.clock = func() time.Time { return now }
			m.focus = focusHistory
			m.SetData([]db.Approval{grant})
			m, cmd := m.Update(makeKeyMsg('x'))
			if cmd != nil || m.confirming != "" || !strings.Contains(m.statusMsg, "current unconsumed") {
				t.Fatalf("historical revoke offered: confirmation=%q status=%q", m.confirming, m.statusMsg)
			}
		})
	}
}

func TestApprovalsViewRepairRequiresSeparateConfirmation(t *testing.T) {
	m := NewApprovalsModel(nil, nil)
	m.focus = focusHistory
	m.SetData([]db.Approval{{ID: "invalid", SignatureVersion: 1}})
	m, cmd := m.Update(makeKeyMsg('R'))
	if cmd != nil || m.confirming != "repair" || !strings.Contains(m.renderConfirmation(), "Valid grants are refused") {
		t.Fatalf("repair confirmation %+v %v", m.confirming, cmd != nil)
	}
	m, cmd = m.Update(makeKeyMsg('n'))
	if cmd != nil || m.confirming != "" {
		t.Fatal("repair cancel did not clear")
	}
	m, _ = m.Update(makeKeyMsg('R'))
	m, cmd = m.Update(makeKeyMsg('y'))
	if cmd == nil || m.confirming != "" {
		t.Fatal("explicit confirmation did not produce local repair command")
	}
}

func TestApprovalsViewExecutesConfirmedRecoveryAgainstSignedState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	database, err := db.OpenDB(path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	secret := make([]byte, 32)
	manager, err := approve.NewManager(database, secret)
	if err != nil {
		t.Fatal(err)
	}
	key := core.AuthorizationKeyV2(secret, false, "repair fixture")
	if err := manager.CreateApproval(key, "APPROVAL", "forever", ""); err != nil {
		t.Fatal(err)
	}
	model := func() ApprovalsModel {
		t.Helper()
		rows, err := database.ListApprovals(10)
		if err != nil || len(rows) != 1 {
			t.Fatalf("history %+v %v", rows, err)
		}
		m := NewApprovalsModel(database, secret)
		m.focus = focusHistory
		m.SetData(rows)
		return m
	}
	confirm := func(m ApprovalsModel, key rune) ApprovalsModel {
		t.Helper()
		m, cmd := m.Update(makeKeyMsg(key))
		if cmd != nil || m.confirming == "" {
			t.Fatal("missing confirmation")
		}
		m, cmd = m.Update(makeKeyMsg('y'))
		if cmd == nil {
			t.Fatal("missing command")
		}
		m, _ = m.Update(cmd())
		return m
	}
	if m := confirm(model(), 'R'); !strings.Contains(m.statusMsg, "valid") {
		t.Fatalf("valid repair not refused: %s", m.statusMsg)
	}
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if _, err := raw.Exec("UPDATE approvals SET hmac='damaged'"); err != nil {
		t.Fatal(err)
	}
	if m := confirm(model(), 'x'); !strings.HasPrefix(m.statusMsg, errMsgPrefix) {
		t.Fatalf("ordinary revoke not refused: %s", m.statusMsg)
	}
	if m := confirm(model(), 'R'); !strings.Contains(m.statusMsg, "Invalid grant removed") {
		t.Fatalf("repair result: %s", m.statusMsg)
	}
	if rows, err := database.ListApprovals(10); err != nil || len(rows) != 0 {
		t.Fatalf("repair retained grant %+v %v", rows, err)
	}
	if err := manager.CreateApproval(key, "APPROVAL", "forever", ""); err != nil {
		t.Fatal(err)
	}
	if m := confirm(model(), 'x'); m.statusMsg != "Revoked" {
		t.Fatalf("ordinary revoke: %s", m.statusMsg)
	}
	if rows, err := database.ListApprovals(10); err != nil || len(rows) != 0 {
		t.Fatalf("revoke retained grant %+v %v", rows, err)
	}
	m := NewApprovalsModel(database, secret)
	m.focus = focusHistory
	m.SetData([]db.Approval{{ID: "consumed", ConsumedAt: ptr(time.Now().Format(db.TimestampMillisFormat))}})
	m, cmd := m.Update(makeKeyMsg('R'))
	if cmd != nil || m.confirming != "" || !strings.Contains(m.statusMsg, "Consumed history") {
		t.Fatal("consumed grant offered repair")
	}
}
