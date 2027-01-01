package tui

import (
	"strings"
	"testing"

	"github.com/php-workx/fuse/internal/db"
)

func TestEventDetailDisplaysAnalysisEvidenceAndMinimum(t *testing.T) {
	model := NewEventsModel()
	model.width = 120
	event := db.EventRecord{Decision: "APPROVAL", EventAnalysis: db.EventAnalysis{
		AnalysisStatus: "incomplete", MinimumDecision: "APPROVAL", PolicyState: "last_known_good", AnalysisReasonCodes: []string{"dynamic_context", "dynamic_target"},
	}}
	output := model.renderDetail(&event)
	for _, want := range []string{"Analysis:", "incomplete", "Minimum:", "APPROVAL", "Policy:", "last_known_good", "Evidence:", "dynamic_context", "dynamic_target"} {
		if !strings.Contains(output, want) {
			t.Errorf("missing %q in event detail: %s", want, output)
		}
	}
}

func TestStatsViewShowsDiagnosticsAlongsideJudgeInLimitedHeight(t *testing.T) {
	model := NewStatsModel()
	model.SetSize(120, 40)
	model.SetData(db.EventSummary{Total: 7, ByAnalysisStatus: map[string]int{"incomplete": 7}, AnalysisBySourceAgent: map[string]int{"hook/claude / incomplete": 7}, ApprovalBySourceAgent: map[string]int{"hook/claude": 7}})
	model.SetJudgeSummary(db.JudgeSummary{Evaluated: 2, Agreed: 1, WouldUpgrade: 1})
	output := model.View()
	for _, want := range []string{"Analysis by source/agent", "Approval by source/agent", "hook/claude / incomplete", "Judge Accuracy"} {
		if !strings.Contains(output, want) {
			t.Errorf("missing %q in compact combined stats view: %s", want, output)
		}
	}
}
