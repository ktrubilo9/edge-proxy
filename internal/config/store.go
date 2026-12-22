package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

// CheckConfig reads path and reports every independent problem. It does not
// modify the file or open a port. Load failures, including a missing file and
// broken JSON, are returned as-is.
func CheckConfig(path string) error {
	cfg, err := LoadConfig(path)
	if err != nil {
		return err
	}
	return ValidateConfig(cfg)
}

func LoadConfig(path string) (*FullConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	// Ignoring an unknown setting would silently replace it with a default. For
	// a renamed one, such as the health check settings of v0.1.0-alpha, that
	// meant running without health checks.
	var fullConfig FullConfig
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&fullConfig); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("parse %s: unexpected data after the configuration", path)
	}

	ApplyDefaults(&fullConfig)
	return &fullConfig, nil
}

func SaveConfig(path string, cfg *FullConfig) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}

	// Write, sync and then rename so neither a crash nor a power cut can leave a
	// partially encoded JSON file at the configured path. The temporary file must
	// share its directory because rename atomicity is only expected on the same
	// filesystem.
	tmpPath := path + ".tmp"
	if err := writeSyncedFile(tmpPath, data); err != nil {
		return err
	}

	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// writeSyncedFile writes data to path and flushes it to disk before closing, so
// a power cut after the rename cannot leave an empty or incomplete file. If the
// write fails after the file was opened, the incomplete file is removed.
func writeSyncedFile(path string, data []byte) (err error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		// Nothing was written, and whatever is already at path, such as a
		// directory, is left alone.
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(path)
		}
	}()

	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.Sync()
}
