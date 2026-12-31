package core

import (
	"reflect"
	"strings"
	"testing"

	"mvdan.cc/sh/v3/syntax"
)

// Exercise options that do not launch anything, missing required delimiters,
// and shell-string options with the real launcher argument parser.
func TestExtractLauncherCommand_ArgumentBoundaries(t *testing.T) {
	for _, tc := range []struct {
		tokens []string
		want   string
		ok     bool
	}{
		{[]string{"chrt", "--pid", "123"}, "", false},
		{[]string{"mise", "exec", "python"}, "", false},
		{[]string{"nix", "develop", "profile"}, "", false},
		{[]string{"uv", "run"}, "", false},
		{[]string{"uv", "sync"}, "", false},
		{[]string{"doppler", "run", "--command=git reset --hard"}, "git reset --hard", true},
		{[]string{"mise", "exec", "python", "--", "git", "status"}, "git status", true},
		{[]string{"nix", "develop", "profile", "-c", "git", "status"}, "git status", true},
	} {
		got, ok := extractLauncherCommand(tc.tokens, 0, launcherSpecs[tc.tokens[0]])
		if got != tc.want || ok != tc.ok {
			t.Errorf("extractLauncherCommand(%v) = %q, %t; want %q, %t", tc.tokens, got, ok, tc.want, tc.ok)
		}
	}
}

func TestSkipTimeAndExecArgs_ExplicitValuesAndExhaustion(t *testing.T) {
	for _, tc := range []struct {
		tokens []string
		want   int
		skip   func([]string, int) int
	}{
		{[]string{"-o", "report", "git", "status"}, 2, skipTimeArgs},
		{[]string{"--output=report", "--format=elapsed", "git"}, 2, skipTimeArgs},
		{[]string{"-p", "-o", "report"}, 3, skipTimeArgs},
		{[]string{"-cl", "-a", "alias", "git"}, 3, skipExecArgs},
		{[]string{"-c", "-l"}, 2, skipExecArgs},
	} {
		if got := tc.skip(tc.tokens, 0); got != tc.want {
			t.Errorf("skip(%v) = %d, want %d", tc.tokens, got, tc.want)
		}
	}
}

func TestAppendInnerCommand_RecursionLimitAndFailurePropagation(t *testing.T) {
	var result ClassifiedCommand
	inner := "bash -c 'git reset --hard'"
	appendInnerCommand(t.Context(), &result, inner, maxRecursionDepth, true)
	if !reflect.DeepEqual(result.Inner, []string{inner}) {
		t.Fatalf("recursion limit must retain only inner command: %+v", result.Inner)
	}
	result = ClassifiedCommand{}
	appendInnerCommand(t.Context(), &result, "bash -c", 0, true)
	if !result.ExtractionFailed {
		t.Fatal("nested extraction failure must propagate")
	}
}

func TestJoinLauncherArgs_RoundTrip(t *testing.T) {
	tokens := []string{"bash", "-c", "echo 'a b'; git status", "a\\b", "x\"y", "#fixture", "", "file#suffix"}
	got, unbalanced := tokenizeQuoteAware(joinLauncherArgs(tokens))
	if unbalanced || !reflect.DeepEqual(got, tokens) {
		t.Fatalf("reconstructed arguments = %q, unbalanced=%t; want %q", got, unbalanced, tokens)
	}
	prog, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(joinLauncherArgs(tokens)), "")
	if err != nil || len(prog.Stmts) != 1 {
		t.Fatalf("shell AST reparse failed: %v", err)
	}
	call, ok := prog.Stmts[0].Cmd.(*syntax.CallExpr)
	if !ok {
		t.Fatalf("reparse produced %T", prog.Stmts[0].Cmd)
	}
	facts, parsed := callWordFacts(call)
	if anyUnknown(facts) || !reflect.DeepEqual(parsed, tokens) {
		t.Fatalf("shell AST arguments = %q; want %q", parsed, tokens)
	}
}
