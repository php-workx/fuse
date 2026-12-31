package core

import (
	"testing"

	"mvdan.cc/sh/v3/syntax"
)

func TestKnownRedirectWithHostRelativeDeviceSpelling(t *testing.T) {
	// Windows filepath.IsAbs reports false for POSIX device names. Pass that
	// host path fact explicitly so the policy distinction is exercised on every OS.
	for _, row := range []struct {
		target string
		status AnalysisStatus
		floor  Decision
	}{
		{"/dev/null", AnalysisComplete, DecisionSafe},
		{"/dev/stdout", AnalysisComplete, DecisionSafe},
		{"/dev/stderr", AnalysisComplete, DecisionSafe},
		{"dev/null", AnalysisIncomplete, DecisionApproval},
	} {
		t.Run(row.target, func(t *testing.T) {
			for _, local := range []bool{false, true} {
				var scan shellEvidenceBudget
				scan.visitKnownRedirect(&syntax.Redirect{Op: syntax.RdrOut}, row.target, local, false)
				evidence := scan.relativeRedirectEvidence("")
				if evidence.Status != row.status || evidence.Floor() != row.floor {
					t.Fatalf("local=%v: got evidence=%+v; want status=%v floor=%v", local, evidence, row.status, row.floor)
				}
			}
		})
	}
}
