package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/php-workx/fuse/internal/core"
	"github.com/php-workx/fuse/internal/runtimepolicy"
)

// Format strings for classification/inspection output.
const (
	fmtDecision = "  Decision:   %s\n"
	fmtReason   = "  Reason:     %s\n"
)

var testCmd = &cobra.Command{
	Use:     "test",
	Short:   "Test commands for dry-run classification and inspection",
	GroupID: groupObserve,
}

var testClassifyCmd = &cobra.Command{
	Use:   "classify [command...]",
	Short: "Dry-run classification of a shell command (no execution)",
	Long:  "Classify a command and print the result without executing it.",
	Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		command := strings.Join(args, " ")
		jsonOutput, _ := cmd.Flags().GetBool("json")
		profile, _ := cmd.Flags().GetString("profile")
		return runTestClassifyWithOptions(command, jsonOutput, profile)
	},
}

var testInspectCmd = &cobra.Command{
	Use:   "inspect <file>",
	Short: "Dry-run file inspection",
	Long:  "Inspect a file and print the signals found, risk assessment, and hash.",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runTestInspect(args[0])
	},
}

func init() {
	testClassifyCmd.Flags().Bool("json", false, "Emit versioned, command-free JSON")
	testClassifyCmd.Flags().String("profile", "", "Evaluate profile without judge (current, relaxed, balanced, strict)")
	testCmd.AddCommand(testClassifyCmd)
	testCmd.AddCommand(testInspectCmd)
	rootCmd.AddCommand(testCmd)
}

// runTestClassify performs a dry-run classification of a command.
func runTestClassify(command string) error {
	return runTestClassifyWithOptions(command, false, "")
}

func runTestClassifyWithOptions(command string, jsonOutput bool, profile string) error {
	cwd, _ := os.Getwd()

	req := core.ShellRequest{
		RawCommand: command,
		Cwd:        cwd,
		Source:     "test",
	}

	snapshot, err := runtimepolicy.Load(false)
	if err != nil {
		return err
	}
	cfg, err := diagnosticProfile(profile, snapshot.Config)
	if err != nil {
		return err
	}
	req.URLPolicy = snapshot.URLs
	result, err := core.Classify(req, snapshot.Evaluator)
	if err != nil {
		return fmt.Errorf("classification error: %w", err)
	}

	if jsonOutput {
		return writeClassifierJSON(os.Stdout, command, result, cfg, string(snapshot.Policy.State))
	}

	// Print the result.
	fmt.Println("Classification Result")
	fmt.Println("=====================")
	fmt.Printf("  Command:    %s\n", command)
	fmt.Printf(fmtDecision, result.Decision)
	fmt.Printf(fmtReason, result.Reason)
	if profile != "" {
		fmt.Printf("  Profile:    %s (no judge)\n  Effective:  %s\n", cfg.Profile, diagnosticSummary(result, cfg).EffectiveDecision)
	}
	fmt.Printf("  Analysis:   %s\n", result.Evidence.Status)
	if len(result.Evidence.Codes) > 0 {
		fmt.Printf("  Evidence:   %s\n", strings.Join(result.Evidence.Codes, ", "))
	}
	if result.Evidence.Floor() != core.DecisionSafe {
		fmt.Printf("  Minimum:    %s\n", result.Evidence.Floor())
	}
	if result.RuleID != "" {
		fmt.Printf("  Rule ID:    %s\n", result.RuleID)
	}

	if len(result.SubResults) > 0 {
		fmt.Println()
		fmt.Println("Sub-command Results")
		fmt.Println("-------------------")
		for i := range result.SubResults {
			sub := &result.SubResults[i]
			fmt.Printf("  [%d] %s\n", i+1, sub.Command)
			fmt.Printf("      Decision: %s\n", sub.Decision)
			fmt.Printf("      Reason:   %s\n", sub.Reason)
			if sub.RuleID != "" {
				fmt.Printf("      Rule ID:  %s\n", sub.RuleID)
			}
		}
	}

	return nil
}

// runTestInspect performs a dry-run file inspection.
func runTestInspect(path string) error {
	cwd, _ := os.Getwd()

	// Resolve relative path.
	if !isAbsPath(path) && cwd != "" {
		path = filepath.Join(cwd, path)
	}

	inspection, err := core.InspectFile(path, core.DefaultMaxBytes)
	if err != nil {
		return fmt.Errorf("inspection error: %w", err)
	}

	fmt.Println("File Inspection Result")
	fmt.Println("======================")
	fmt.Printf("  Path:       %s\n", inspection.Path)
	fmt.Printf("  Exists:     %v\n", inspection.Exists)

	if !inspection.Exists {
		fmt.Printf(fmtDecision, inspection.Decision)
		fmt.Printf(fmtReason, inspection.Reason)
		return nil
	}

	fmt.Printf("  Size:       %d bytes\n", inspection.Size)
	fmt.Printf("  Truncated:  %v\n", inspection.Truncated)
	fmt.Printf("  Hash:       %s\n", inspection.Hash)
	fmt.Printf(fmtDecision, inspection.Decision)
	fmt.Printf(fmtReason, inspection.Reason)

	if len(inspection.Signals) > 0 {
		fmt.Println()
		fmt.Println("Signals")
		fmt.Println("-------")
		for i, sig := range inspection.Signals {
			fmt.Printf("  [%d] Category: %s\n", i+1, sig.Category)
			fmt.Printf("      Pattern:  %s\n", sig.Pattern)
			fmt.Printf("      Line:     %d\n", sig.Line)
			fmt.Printf("      Match:    %s\n", sig.Match)
		}
	}

	return nil
}

// isAbsPath returns true if the path is absolute.
func isAbsPath(path string) bool {
	return path != "" && path[0] == '/'
}
