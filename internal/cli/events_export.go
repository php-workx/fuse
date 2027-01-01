package cli

import (
	"encoding/json"
	"io"

	"github.com/php-workx/fuse/internal/db"
	"github.com/php-workx/fuse/internal/monitor"
)

type eventsEnvelopeV2 = monitor.EventsEnvelopeV2

func writeEventsV2(w io.Writer, events []db.EventRecord) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	return encoder.Encode(monitor.EventsV2(events))
}

func exportLabel(value string, allowed ...string) string {
	return monitor.ExportLabel(value, allowed...)
}
func exportDecision(value string) string { return monitor.ExportDecision(value) }
