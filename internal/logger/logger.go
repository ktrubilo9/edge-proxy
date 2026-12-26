// Package logger sets up log/slog, which the proxy logs with.
package logger

import (
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"

	"github.com/ktrubilo9/tryout/internal/config"
)

// Setup makes slog write to w as configured.
func Setup(cfg config.LoggingConfig, w io.Writer) error {
	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.Level)); err != nil {
		return fmt.Errorf("logging level: %w", err)
	}

	handler := slog.DiscardHandler
	if cfg.Enabled {
		handler = slog.NewTextHandler(w, &slog.HandlerOptions{Level: level})
	}
	slog.SetDefault(slog.New(handler))

	// SetDefault also redirects package log, at level info. The errors that end the
	// process are printed with it and must be seen whatever is configured.
	log.SetOutput(os.Stderr)
	log.SetFlags(log.LstdFlags)
	return nil
}
