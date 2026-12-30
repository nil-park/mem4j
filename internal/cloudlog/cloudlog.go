// Package cloudlog writes structured logs for Cloud Logging.
package cloudlog

import (
	"io"
	"log/slog"
)

// New writes the field names that Cloud Logging reads.
func New(w io.Writer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{
		ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
			if len(groups) > 0 {
				return a
			}
			switch a.Key {
			case slog.LevelKey:
				severity := a.Value.String()
				if severity == slog.LevelWarn.String() {
					severity = "WARNING"
				}
				return slog.String("severity", severity)
			case slog.MessageKey:
				a.Key = "message"
			}
			return a
		},
	}))
}
