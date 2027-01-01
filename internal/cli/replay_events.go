package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/db"
	"github.com/php-workx/fuse/internal/runtimepolicy"
)

type replayEventsOptions struct {
	schemaVersion int
	dbPath        string
	limit         int
	json          bool
	top           int
	profile       string
}

type replayEventsReport struct {
	UnrecognizedHistoricalDecisionEvents int                         `json:"unrecognized_historical_decision_events"`
	UnreplayableEvents                   int                         `json:"unreplayable_events"`
	ClassificationErrorCount             int                         `json:"classification_error_count"`
	HistoricalAnalysisByStatus           map[string]int              `json:"historical_analysis_by_status"`
	HistoricalPolicyByState              map[string]int              `json:"historical_policy_by_state"`
	ReplayDriftBySourceAgent             map[string]int              `json:"replay_drift_by_source_agent"`
	ReplayArtifactBySourceAgent          map[string]int              `json:"replay_artifact_by_source_agent"`
	NonShellEvents                       int                         `json:"non_shell_events"`
	ComparableUniqueKeys                 int                         `json:"comparable_unique_keys"`
	ComparableHistoricalApprovalKeys     int                         `json:"comparable_historical_approval_keys"`
	ComparableCurrentApprovalKeys        int                         `json:"comparable_current_approval_keys"`
	ComparableExcludedEvents             int                         `json:"comparable_excluded_events"`
	Profile                              string                      `json:"profile"`
	ClassifiedEvents                     int                         `json:"classified_events"`
	ComparableEvents                     int                         `json:"comparable_events"`
	RedactedEvents                       int                         `json:"redacted_events"`
	TruncatedEvents                      int                         `json:"truncated_events"`
	UnknownSimpleEvents                  int                         `json:"unknown_simple_events"`
	AnalysisByStatus                     map[string]int              `json:"analysis_by_status"`
	MandatoryReasonCounts                map[string]int              `json:"mandatory_reason_counts"`
	ComparableNewApprovalPromptKeys      int                         `json:"comparable_new_approval_prompt_keys"`
	ComparableHistoricalApprovalEvents   int                         `json:"comparable_historical_approval_events"`
	ComparableCurrentApprovalEvents      int                         `json:"comparable_current_approval_events"`
	Total                                int                         `json:"total"`
	HistoricalByDecision                 map[string]int              `json:"historical_by_decision"`
	CurrentByDecision                    map[string]int              `json:"current_by_decision"`
	DecisionMatrix                       map[string]map[string]int   `json:"decision_matrix"`
	HistoricalApprovalEvents             int                         `json:"historical_approval_events"`
	CurrentApprovalEvents                int                         `json:"current_approval_events"`
	DedupedApprovalPromptKeys            int                         `json:"deduped_approval_prompt_keys"`
	EstimatedLivePromptKeys              int                         `json:"estimated_live_prompt_keys"`
	ReplayDriftApprovalEvents            int                         `json:"replay_drift_approval_events"`
	ReplayDriftPromptKeys                int                         `json:"replay_drift_prompt_keys"`
	ReplayArtifactApprovalEvents         int                         `json:"replay_artifact_approval_events"`
	ReplayArtifactPromptKeys             int                         `json:"replay_artifact_prompt_keys"`
	ArtifactAdjustedLivePromptKeys       int                         `json:"artifact_adjusted_live_prompt_keys"`
	RemainingClusters                    []replayEventsCluster       `json:"remaining_clusters"`
	ReplayDriftClusters                  []replayEventsCluster       `json:"replay_drift_clusters"`
	ReplayArtifactClusters               []replayEventsCluster       `json:"replay_artifact_clusters"`
	ClassificationErrors                 []replayClassificationError `json:"classification_errors,omitempty"`
}

type replayEventsCluster struct {
	Count                 int            `json:"count"`
	Decision              string         `json:"decision"`
	Reason                string         `json:"reason"`
	RuleID                string         `json:"rule_id,omitempty"`
	PromptKeys            int            `json:"prompt_keys"`
	HistoricalByDecision  map[string]int `json:"historical_by_decision"`
	Example               string         `json:"example"`
	Source                string         `json:"source,omitempty"`
	Agent                 string         `json:"agent,omitempty"`
	Workspace             string         `json:"workspace,omitempty"`
	ParseErrorFingerprint string         `json:"parse_error_fingerprint,omitempty"`

	promptKeySet map[string]bool
}

type replayClassificationError struct {
	EventID int64  `json:"event_id"`
	Error   string `json:"error"`
}

var replayEventsOpts replayEventsOptions

var testReplayEventsCmd = &cobra.Command{
	Use:   "replay-events",
	Short: "Replay historical events through the current classifier",
	Long:  "Replay historical Fuse event commands through the current classifier without executing them.",
	RunE: func(cmd *cobra.Command, args []string) error {
		return runReplayEvents(&replayEventsOpts)
	},
}

func init() {
	testReplayEventsCmd.Flags().StringVar(&replayEventsOpts.dbPath, "db", "", "Path to events database (default: configured Fuse database path)")
	testReplayEventsCmd.Flags().IntVar(&replayEventsOpts.limit, "limit", 0, "Maximum number of events to replay (0 = all)")
	testReplayEventsCmd.Flags().BoolVar(&replayEventsOpts.json, "json", false, "Emit JSON")
	testReplayEventsCmd.Flags().IntVar(&replayEventsOpts.schemaVersion, "schema-version", 1, "JSON format: 1 legacy, 2 aggregate without request details")
	testReplayEventsCmd.Flags().IntVar(&replayEventsOpts.top, "top", 20, "Number of clusters to show per cluster type (0 = all)")
	testReplayEventsCmd.Flags().StringVar(&replayEventsOpts.profile, "profile", "",
		"Evaluate profile without judge (default: structural only; current, relaxed, balanced, strict)")
	testCmd.AddCommand(testReplayEventsCmd)
}

func runReplayEvents(opts *replayEventsOptions) error {
	if err := validateDiagnosticVersion(opts.schemaVersion, opts.json); err != nil {
		return err
	}
	snapshot, err := runtimepolicy.Load(false)
	if err != nil {
		return err
	}
	dbPath := opts.dbPath
	if dbPath == "" {
		dbPath = config.DBPath()
	}
	if _, statErr := os.Stat(dbPath); statErr != nil {
		if os.IsNotExist(statErr) {
			if opts.json {
				if opts.schemaVersion == 2 {
					return writeReplayV2(os.Stdout, &replayEventsReport{})
				}
				fmt.Println("{}")
			} else {
				fmt.Println("No fuse events database found.")
			}
			return nil
		}
		return statErr
	}

	cfg, err := diagnosticProfile(opts.profile, snapshot.Config)
	if err != nil {
		return err
	}
	if opts.profile == "" {
		cfg = nil
	}
	database, cleanup, err := openReplaySnapshot(dbPath)
	if err != nil {
		return err
	}
	defer cleanup()

	report, err := buildReplayEventsReport(database, snapshot.Evaluator, snapshot.URLs, opts.limit, opts.top, cfg)
	if err != nil {
		return err
	}

	if opts.json {
		if opts.schemaVersion == 2 {
			return writeReplayV2(os.Stdout, report)
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(report)
	}
	printReplayEventsReport(report)
	return nil
}

func buildReplayEventsReport(
	database *db.DB, evaluator core.PolicyEvaluator, urls *core.URLPolicy, limit, top int, cfg *config.Config,
) (*replayEventsReport, error) {
	events, err := database.ListEventsForReplay(limit)
	if err != nil {
		return nil, err
	}

	report := &replayEventsReport{
		HistoricalByDecision:       make(map[string]int),
		CurrentByDecision:          make(map[string]int),
		DecisionMatrix:             make(map[string]map[string]int),
		Profile:                    "structural",
		AnalysisByStatus:           make(map[string]int),
		MandatoryReasonCounts:      make(map[string]int),
		HistoricalAnalysisByStatus: make(map[string]int), HistoricalPolicyByState: make(map[string]int),
		ReplayDriftBySourceAgent: make(map[string]int), ReplayArtifactBySourceAgent: make(map[string]int),
	}
	if cfg != nil {
		report.Profile = cfg.Profile
	}
	comparison := replayComparableKeys{all: make(map[string]bool), old: make(map[string]bool), current: make(map[string]bool)}
	clusters := make(map[string]*replayEventsCluster)
	driftClusters := make(map[string]*replayEventsCluster)
	artifactClusters := make(map[string]*replayEventsCluster)
	approvalPromptKeys := make(map[string]bool)
	driftPromptKeys := make(map[string]bool)
	artifactPromptKeys := make(map[string]bool)
	liveKeys := make(map[string]bool)
	adjustedKeys := make(map[string]bool)

	for i := range events {
		event := &events[i]
		oldDecision := recordHistoricalReplayMetadata(report, event)
		if !replayableShellEvent(report, event) {
			continue
		}
		excluded := recordReplayArtifactMarkers(report, event.Command)
		result, err := core.Classify(core.ShellRequest{
			RawCommand: event.Command,
			Cwd:        event.Cwd,
			Source:     event.Source,
			SessionID:  event.SessionID,
			URLPolicy:  urls,
		}, evaluator)
		if err != nil {
			report.ClassificationErrorCount++
			report.ClassificationErrors = append(report.ClassificationErrors, replayClassificationError{
				EventID: event.ID,
				Error:   db.ScrubCredentials(err.Error()),
			})
			continue
		}

		recordReplayEvidence(report, result)
		result = replayProfileResult(result, cfg)
		if !excluded && !isReplayDriftApprovalCandidate(result) && knownReplayDecision(oldDecision) {
			comparison.record(report, result, oldDecision)
		}
		recordDecisionMatrix(report, oldDecision, result.Decision)
		if result.Decision == core.DecisionApproval {
			report.CurrentApprovalEvents++
			approvalPromptKeys[result.DecisionKey] = true
			if isReplayDriftApprovalCandidate(result) {
				report.ReplayDriftApprovalEvents++
				report.ReplayDriftBySourceAgent[replaySourceAgent(event)]++
				driftPromptKeys[result.DecisionKey] = true
				addReplayCluster(driftClusters, event, result, oldDecision)
				continue
			}
			liveKeys[result.DecisionKey] = true
			if fingerprint, ok := replayArtifactFingerprint(event.Command, result); ok {
				report.ReplayArtifactApprovalEvents++
				report.ReplayArtifactBySourceAgent[replaySourceAgent(event)]++
				artifactPromptKeys[result.DecisionKey] = true
				addReplayArtifactCluster(artifactClusters, event, result, oldDecision, fingerprint)
				continue
			}
			adjustedKeys[result.DecisionKey] = true
		}
		if result.Decision == core.DecisionApproval || result.Decision == core.DecisionCaution {
			addReplayCluster(clusters, event, result, oldDecision)
		}
	}

	comparison.finish(report)
	report.DedupedApprovalPromptKeys = len(approvalPromptKeys)
	report.ReplayDriftPromptKeys = len(driftPromptKeys)
	report.ReplayArtifactPromptKeys = len(artifactPromptKeys)
	report.EstimatedLivePromptKeys = len(liveKeys)
	report.ArtifactAdjustedLivePromptKeys = len(adjustedKeys)
	report.RemainingClusters = sortedReplayClusters(clusters, top)
	report.ReplayDriftClusters = sortedReplayClusters(driftClusters, top)
	report.ReplayArtifactClusters = sortedReplayClusters(artifactClusters, top)
	return report, nil
}

func isReplayDriftApprovalCandidate(result *core.ClassifyResult) bool {
	return result.Decision == core.DecisionApproval && result.Reason == "file not found"
}

func replayArtifactFingerprint(command string, result *core.ClassifyResult) (string, bool) {
	if result.Decision != core.DecisionApproval {
		return "", false
	}
	if !strings.HasPrefix(result.Reason, "compound split error with critical indicators") {
		return "", false
	}
	if !containsRedactionMarker(command) {
		return "", false
	}
	return parseErrorFingerprint(result.Reason)
}

func containsRedactionMarker(command string) bool {
	markers := []string{
		"[REDACTED]",
		"[REDACTED JWT]",
		"[REDACTED BASE64]",
		"[REDACTED VENDOR TOKEN]",
		"[REDACTED PEM BLOCK]",
	}
	for _, marker := range markers {
		if strings.Contains(command, marker) {
			return true
		}
	}
	return false
}

// parseErrorFingerprint groups recognizable parser diagnostics across spelling changes.
func parseErrorFingerprint(reason string) (string, bool) {
	lower := strings.ToLower(reason)
	switch {
	case strings.Contains(lower, "encountered )"), strings.Contains(lower, "encountered `)`"):
		return "unexpected-rparen", true
	case strings.Contains(lower, "without closing quote"), strings.Contains(lower, "unterminated"):
		return "unterminated-quote", true
	case strings.Contains(lower, "reached eof"):
		return "eof", true
	default:
		return "", false
	}
}

func addReplayCluster(clusters map[string]*replayEventsCluster, event *db.EventRecord, result *core.ClassifyResult, oldDecision string) {
	key := strings.Join([]string{
		string(result.Decision),
		result.Reason,
		result.RuleID,
		result.DecisionKey,
	}, "\x00")
	cluster := clusters[key]
	if cluster == nil {
		cluster = &replayEventsCluster{
			Decision:             string(result.Decision),
			Reason:               result.Reason,
			RuleID:               result.RuleID,
			HistoricalByDecision: make(map[string]int),
			Example:              event.Command,
			Source:               event.Source,
			Agent:                event.Agent,
			Workspace:            event.WorkspaceRoot,
			promptKeySet:         make(map[string]bool),
		}
		clusters[key] = cluster
	}
	cluster.Count++
	cluster.HistoricalByDecision[oldDecision]++
	if result.DecisionKey != "" {
		cluster.promptKeySet[result.DecisionKey] = true
	}
	cluster.PromptKeys = len(cluster.promptKeySet)
}

func addReplayArtifactCluster(clusters map[string]*replayEventsCluster, event *db.EventRecord, result *core.ClassifyResult, oldDecision, fingerprint string) {
	key := string(result.Decision) + "\x00" + fingerprint
	cluster := clusters[key]
	if cluster == nil {
		cluster = &replayEventsCluster{
			Decision:              string(result.Decision),
			Reason:                result.Reason,
			RuleID:                result.RuleID,
			HistoricalByDecision:  make(map[string]int),
			Example:               event.Command,
			Source:                event.Source,
			Agent:                 event.Agent,
			Workspace:             event.WorkspaceRoot,
			ParseErrorFingerprint: fingerprint,
			promptKeySet:          make(map[string]bool),
		}
		clusters[key] = cluster
	}
	cluster.Count++
	cluster.HistoricalByDecision[oldDecision]++
	if result.DecisionKey != "" {
		cluster.promptKeySet[result.DecisionKey] = true
	}
	cluster.PromptKeys = len(cluster.promptKeySet)
}

func sortedReplayClusters(clusters map[string]*replayEventsCluster, top int) []replayEventsCluster {
	out := make([]replayEventsCluster, 0, len(clusters))
	for _, cluster := range clusters {
		c := *cluster
		c.promptKeySet = nil
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		if core.DecisionSeverity(core.Decision(out[i].Decision)) != core.DecisionSeverity(core.Decision(out[j].Decision)) {
			return core.DecisionSeverity(core.Decision(out[i].Decision)) > core.DecisionSeverity(core.Decision(out[j].Decision))
		}
		if out[i].Reason != out[j].Reason {
			return out[i].Reason < out[j].Reason
		}
		return out[i].Example < out[j].Example
	})
	if top > 0 && len(out) > top {
		out = out[:top]
	}
	return out
}

func printReplayEventsReport(report *replayEventsReport) {
	fmt.Println("Classifier replay audit")
	fmt.Printf("Profile: %s (no judge); comparable: %d / %d; redacted: %d; truncated: %d; unknown simple: %d\n",
		report.Profile, report.ComparableEvents, report.Total, report.RedactedEvents, report.TruncatedEvents, report.UnknownSimpleEvents)
	fmt.Printf("Comparable newly approval-required keys: %d\n", report.ComparableNewApprovalPromptKeys)
	fmt.Printf("Events replayed: %d (selected: %d)\n", report.ClassifiedEvents, report.Total)
	fmt.Printf("Non-shell: %d; unreplayable: %d; unrecognized historical decisions: %d\n",
		report.NonShellEvents, report.UnreplayableEvents, report.UnrecognizedHistoricalDecisionEvents)
	fmt.Printf("Historical APPROVAL events: %d\n", report.HistoricalApprovalEvents)
	fmt.Printf("Current APPROVAL events: %d\n", report.CurrentApprovalEvents)
	fmt.Printf("Deduped approval prompt keys: %d\n", report.DedupedApprovalPromptKeys)
	fmt.Printf("Replay drift approval keys: %d\n", report.ReplayDriftPromptKeys)
	fmt.Printf("Estimated live approval prompt keys: %d\n", report.EstimatedLivePromptKeys)
	fmt.Printf("Replay artifact approval keys: %d\n", report.ReplayArtifactPromptKeys)
	fmt.Printf("Artifact-adjusted live approval prompt keys: %d\n", report.ArtifactAdjustedLivePromptKeys)
	if len(report.ClassificationErrors) > 0 {
		fmt.Printf("Classification errors: %d\n", len(report.ClassificationErrors))
	}

	fmt.Println("\nOld -> current decision matrix")
	w := tabwriter.NewWriter(os.Stdout, 0, 8, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "OLD\tCURRENT\tCOUNT")
	for _, oldDecision := range sortedDecisionKeys(report.DecisionMatrix) {
		for _, newDecision := range sortedCountKeys(report.DecisionMatrix[oldDecision]) {
			_, _ = fmt.Fprintf(w, "%s\t%s\t%d\n", oldDecision, newDecision, report.DecisionMatrix[oldDecision][newDecision])
		}
	}
	_ = w.Flush()

	if len(report.RemainingClusters) == 0 {
		fmt.Println("\nNo remaining APPROVAL or CAUTION clusters.")
	} else {
		fmt.Println("\nTop remaining APPROVAL/CAUTION clusters")
		w = tabwriter.NewWriter(os.Stdout, 0, 8, 2, ' ', 0)
		_, _ = fmt.Fprintln(w, "COUNT\tDECISION\tKEYS\tREASON\tEXAMPLE")
		for i := range report.RemainingClusters {
			cluster := &report.RemainingClusters[i]
			_, _ = fmt.Fprintf(w, "%d\t%s\t%d\t%s\t%s\n",
				cluster.Count,
				cluster.Decision,
				cluster.PromptKeys,
				shorten(cluster.Reason, 80),
				shorten(cluster.Example, 96),
			)
		}
		_ = w.Flush()
	}

	if len(report.ReplayDriftClusters) > 0 {
		fmt.Println("\nReplay drift approval candidates")
		w = tabwriter.NewWriter(os.Stdout, 0, 8, 2, ' ', 0)
		_, _ = fmt.Fprintln(w, "COUNT\tKEYS\tREASON\tEXAMPLE")
		for i := range report.ReplayDriftClusters {
			cluster := &report.ReplayDriftClusters[i]
			_, _ = fmt.Fprintf(w, "%d\t%d\t%s\t%s\n",
				cluster.Count,
				cluster.PromptKeys,
				shorten(cluster.Reason, 80),
				shorten(cluster.Example, 96),
			)
		}
		_ = w.Flush()
	}

	if len(report.ReplayArtifactClusters) > 0 {
		fmt.Println("\nReplay artifact approval candidates")
		w = tabwriter.NewWriter(os.Stdout, 0, 8, 2, ' ', 0)
		_, _ = fmt.Fprintln(w, "COUNT\tKEYS\tFINGERPRINT\tREASON\tEXAMPLE")
		for i := range report.ReplayArtifactClusters {
			cluster := &report.ReplayArtifactClusters[i]
			_, _ = fmt.Fprintf(w, "%d\t%d\t%s\t%s\t%s\n",
				cluster.Count,
				cluster.PromptKeys,
				cluster.ParseErrorFingerprint,
				shorten(cluster.Reason, 80),
				shorten(cluster.Example, 96),
			)
		}
		_ = w.Flush()
	}
}

func normalizeReplayDecision(decision string) string {
	decision = strings.ToUpper(strings.TrimSpace(decision))
	if decision == "" {
		return "UNKNOWN"
	}
	return decision
}

func sortedDecisionKeys(matrix map[string]map[string]int) []string {
	keys := make([]string, 0, len(matrix))
	for key := range matrix {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		severityI := core.DecisionSeverity(core.Decision(keys[i]))
		severityJ := core.DecisionSeverity(core.Decision(keys[j]))
		if severityI != severityJ {
			return severityI > severityJ
		}
		return keys[i] < keys[j]
	})
	return keys
}

func sortedCountKeys(counts map[string]int) []string {
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if counts[keys[i]] != counts[keys[j]] {
			return counts[keys[i]] > counts[keys[j]]
		}
		return keys[i] < keys[j]
	})
	return keys
}
