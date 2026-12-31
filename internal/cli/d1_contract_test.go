package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/php-workx/fuse/internal/config"
	"github.com/php-workx/fuse/internal/db"
)

func TestDiagnosticEntryPointsRejectUnsupportedOrNonJSONSchema(t *testing.T) {
	t.Setenv("FUSE_HOME", t.TempDir())
	oldVersion, oldJSON := statsSchemaVersion, statsJSON
	t.Cleanup(func() { statsSchemaVersion, statsJSON = oldVersion, oldJSON })
	for _, command := range []struct {
		name string
		run  func(int, bool) error
	}{
		{"events", func(version int, jsonOutput bool) error {
			return runEvents(&eventsOptions{schemaVersion: version, json: jsonOutput})
		}},
		{"stats", func(version int, jsonOutput bool) error {
			statsSchemaVersion, statsJSON = version, jsonOutput
			return runStats()
		}},
		{"replay", func(version int, jsonOutput bool) error {
			return runReplayEvents(&replayEventsOptions{schemaVersion: version, json: jsonOutput})
		}},
	} {
		t.Run(command.name, func(t *testing.T) {
			for _, tc := range []struct {
				version int
				json    bool
				want    string
			}{{3, true, "unsupported diagnostic schema version"}, {2, false, "requires --json"}} {
				out, _, err := captureCLIOutput(t, func() error { return command.run(tc.version, tc.json) })
				if err == nil || !strings.Contains(err.Error(), tc.want) || out != "" {
					t.Fatalf("schema %d/json=%t: output=%q err=%v", tc.version, tc.json, out, err)
				}
			}
		})
	}
	if _, err := os.Stat(config.DBPath()); !os.IsNotExist(err) {
		t.Fatalf("invalid diagnostics should not create a database: %v", err)
	}
}

func TestVersionedStatsAndReplayEmptyDatabaseUseEnvelopes(t *testing.T) {
	t.Setenv("FUSE_HOME", t.TempDir())
	oldVersion, oldJSON := statsSchemaVersion, statsJSON
	t.Cleanup(func() { statsSchemaVersion, statsJSON = oldVersion, oldJSON })
	statsSchemaVersion, statsJSON = 2, true
	for _, command := range []struct {
		name string
		run  func() error
	}{
		{"stats", runStats},
		{"replay", func() error {
			return runReplayEvents(&replayEventsOptions{schemaVersion: 2, json: true, dbPath: filepath.Join(t.TempDir(), "absent.db")})
		}},
	} {
		t.Run(command.name, func(t *testing.T) {
			out, _, err := captureCLIOutput(t, command.run)
			if err != nil {
				t.Fatal(err)
			}
			var envelope struct {
				SchemaVersion int            `json:"schema_version"`
				Report        map[string]any `json:"report"`
			}
			if err := json.Unmarshal([]byte(out), &envelope); err != nil || envelope.SchemaVersion != 2 || envelope.Report == nil {
				t.Fatalf("empty database must use versioned envelope: %q (%v)", out, err)
			}
		})
	}
}

func TestVersionedEventTimestampDoesNotRetainUnrecognizedText(t *testing.T) {
	var output bytes.Buffer
	rows := []db.EventRecord{
		{ID: 1, Timestamp: "synthetic-private-non-timestamp", Decision: "SAFE"},
		{ID: 2, Timestamp: "2026-03-20T14:32:05.123+01:00", Decision: "SAFE"},
	}
	if err := writeEventsV2(&output, rows); err != nil {
		t.Fatal(err)
	}
	var envelope eventsEnvelopeV2
	if err := json.Unmarshal(output.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if len(envelope.Events) != 2 || envelope.Events[0].Timestamp != "" || envelope.Events[1].Timestamp != "2026-03-20T13:32:05.123Z" || strings.Contains(output.String(), "synthetic-private") {
		t.Fatalf("invalid timestamp exported or real timestamp misnormalized: %s", output.String())
	}
}
