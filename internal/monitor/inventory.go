package monitor

import (
	"context"

	"github.com/php-workx/fuse/internal/config"
)

// IntegrationInventory reports only static configuration. It contains no paths,
// command strings, proxy names, credentials, or live host claims.
type IntegrationInventory struct {
	Claude            ClaudeInventory `json:"claude"`
	Codex             CodexInventory  `json:"codex"`
	MCP               MCPInventory    `json:"mcp"`
	LiveCertification string          `json:"live_certification"`
}

type ClaudeInventory struct {
	State           string `json:"state"`
	Bash            bool   `json:"bash"`
	MCP             bool   `json:"mcp"`
	NativeFiles     int    `json:"native_files"`
	SkillShell      bool   `json:"skill_shell"`
	NativeSearch    bool   `json:"native_search"`
	FailureBlocking bool   `json:"failure_blocking"`
}

type CodexInventory struct {
	State string `json:"state"`
	Mode  string `json:"mode"`
}

type MCPInventory struct {
	State      string `json:"state"`
	ProxyCount int    `json:"proxy_count"`
}

type InventoryProvider func(context.Context, *config.Config) IntegrationInventory

func UnknownInventory() IntegrationInventory {
	return IntegrationInventory{
		Claude:            ClaudeInventory{State: "unavailable"},
		Codex:             CodexInventory{State: "unavailable", Mode: "unknown"},
		MCP:               MCPInventory{State: "unavailable"},
		LiveCertification: "unverified",
	}
}

// WithInventory associates a read-only host configuration provider with this
// reader before serving requests; the returned copy is immutable thereafter.
func (r *Reader) WithInventory(provider InventoryProvider) *Reader {
	next := *r
	next.inventory = provider
	return &next
}
