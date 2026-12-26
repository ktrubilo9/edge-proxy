package logger

import (
	"bytes"
	"log"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/ktrubilo9/tryout/internal/config"
)

func TestSetup(t *testing.T) {
	previous := slog.Default()
	t.Cleanup(func() {
		slog.SetDefault(previous)
		log.SetOutput(os.Stderr)
		log.SetFlags(log.LstdFlags)
	})

	tests := map[string]struct {
		cfg  config.LoggingConfig
		want []string
	}{
		"info":          {config.LoggingConfig{Enabled: true, Level: "info"}, []string{"INFO", "ERROR"}},
		"error":         {config.LoggingConfig{Enabled: true, Level: "error"}, []string{"ERROR"}},
		"in upper case": {config.LoggingConfig{Enabled: true, Level: "DEBUG"}, []string{"DEBUG", "INFO", "ERROR"}},
		"disabled":      {config.LoggingConfig{Level: "debug"}, nil},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var output bytes.Buffer
			stop, err := Setup(tc.cfg, &output)
			if err != nil {
				t.Fatal(err)
			}
			slog.Debug("test")
			slog.Info("test")
			slog.Error("test")
			stop()

			var levels []string
			for line := range strings.Lines(output.String()) {
				_, rest, _ := strings.Cut(line, "level=")
				level, _, _ := strings.Cut(rest, " ")
				levels = append(levels, level)
			}
			if strings.Join(levels, " ") != strings.Join(tc.want, " ") {
				t.Errorf("logged levels %v, want %v", levels, tc.want)
			}
			if log.Writer() != os.Stderr {
				t.Error("fatal errors do not reach stderr")
			}
		})
	}

	if _, err := Setup(config.LoggingConfig{Level: "loud"}, &bytes.Buffer{}); err == nil {
		t.Error("an unknown level was accepted")
	}
}

// A client chooses values such as the request ID, and must not be able to make up
// other fields with them.
func TestValuesCannotAddFields(t *testing.T) {
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
	var output bytes.Buffer
	stop, err := Setup(config.LoggingConfig{Enabled: true, Level: "info"}, &output)
	if err != nil {
		t.Fatal(err)
	}

	slog.Info("test", "request_id", "x status=200")
	stop()
	if want := `request_id="x status=200"`; !strings.Contains(output.String(), want) {
		t.Errorf("output %q does not contain %q", output.String(), want)
	}
}
