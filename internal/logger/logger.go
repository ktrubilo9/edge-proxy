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

// Setup makes slog write to w as configured. Entries reach w after a short delay;
// stop writes the remaining ones and must be called before the process exits.
func Setup(cfg config.LoggingConfig, w io.Writer) (stop func(), err error) {
	var level slog.Level
	if err := level.UnmarshalText([]byte(cfg.Level)); err != nil {
		return nil, fmt.Errorf("logging level: %w", err)
	}

	handler := slog.DiscardHandler
	stop = func() {}
	if cfg.Enabled {
		out := newBuffer(w)
		handler = slog.NewTextHandler(out, &slog.HandlerOptions{Level: level})
		stop = out.close
	}
	slog.SetDefault(slog.New(handler))

	// SetDefault also redirects package log, at level info. The errors that end the
	// process are printed with it and must be seen whatever is configured.
	log.SetOutput(os.Stderr)
	log.SetFlags(log.LstdFlags)
	return stop, nil
}
