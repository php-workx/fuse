package core

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
)

// Decision represents the safety classification of a command.
type Decision string

const (
	DecisionSafe     Decision = "SAFE"
	DecisionCaution  Decision = "CAUTION"
	DecisionApproval Decision = "APPROVAL"
	DecisionBlocked  Decision = "BLOCKED"
)

// decisionSeverity maps decisions to their severity level for comparison.
var decisionSeverity = map[Decision]int{
	DecisionSafe:     0,
	DecisionCaution:  1,
	DecisionApproval: 2,
	DecisionBlocked:  3,
}

// MaxDecision returns the most restrictive of two decisions.
func MaxDecision(a, b Decision) Decision {
	if decisionSeverity[a] >= decisionSeverity[b] {
		return a
	}
	return b
}

// DecisionSeverity returns the numeric severity level for a decision.
// SAFE=0, CAUTION=1, APPROVAL=2, BLOCKED=3, unknown=-1.
func DecisionSeverity(d Decision) int {
	if s, ok := decisionSeverity[d]; ok {
		return s
	}
	return -1
}

// BuiltinMatch holds the result of a builtin rule evaluation,
// including whether the match should be enforced or only logged.
type BuiltinMatch struct {
	Decision            Decision
	Reason              string
	RuleID              string
	DryRun              bool // true if this match should be logged but not enforced
	TagOverrideEnforced bool // true if this match was enforced by an explicit tag_override
}

// ShellRequest represents an incoming command to classify.
type ShellRequest struct {
	RawCommand string
	Cwd        string
	Source     string
	SessionID  string
	URLPolicy  *URLPolicy
}

// ClassifiedCommand holds the result of classification normalization.
type ClassifiedCommand struct {
	budget                 *analysisRun
	startupEnv             map[string]string
	Outer                  string
	Inner                  []string
	EscalateClassification bool
	ExtractionFailed       bool
	ForeignContext         bool // execution cwd/filesystem is not local
	SensitiveEnvAssignment bool // true when a security-sensitive env var assignment was detected and stripped
	Evidence               AnalysisEvidence
}

// InputDigest records an actual referenced-input inspection in traversal order.
// An empty Digest means full-content identity was unavailable, not a hash.
type InputDigest struct {
	Digest string
}

// ComputeDecisionKey identifies a normalized classification for diagnostics.
// AuthorizationKeyV2 separately binds approvals to exact operation context.
func ComputeDecisionKey(displayNormalized, fileHash string) string {
	h := sha256.New()
	writeField(h, displayNormalized)
	writeField(h, fileHash)
	return hex.EncodeToString(h.Sum(nil))
}

// writeField writes a length-prefixed string to the hash.
func writeField(h hash.Hash, s string) {
	length := make([]byte, 4)
	binary.BigEndian.PutUint32(length, uint32(len(s)))
	h.Write(length)
	h.Write([]byte(s))
}

// AuthorizationKeyV2 domain-separates exact operation context from diagnostic
// decision keys. The caller supplies the installation key, policy and execution identity.
func AuthorizationKeyV2(secret []byte, onceOnly bool, fields ...string) string {
	if len(secret) != 32 {
		return ""
	}
	prefix := "auth:v2:"
	if onceOnly {
		prefix = "unverified:v2:"
	}
	// Keep the keyed authentication writer distinct from the diagnostic hash
	// writer: authorization fields can contain credentials.
	mac := hmac.New(sha256.New, secret)
	var length [4]byte
	for _, field := range append([]string{"fuse:authorization:v2:hmac-sha256", prefix}, fields...) {
		binary.BigEndian.PutUint32(length[:], uint32(len(field)))
		mac.Write(length[:])
		mac.Write([]byte(field))
	}
	return prefix + hex.EncodeToString(mac.Sum(nil))
}
