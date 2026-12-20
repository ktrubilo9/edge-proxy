package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSaveConfigWritesTheConfigurationAndNoTemporaryFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	want := &FullConfig{}
	ApplyDefaults(want)

	if err := SaveConfig(path, want); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	loaded, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig of saved config: %v", err)
	}
	if !reflect.DeepEqual(loaded, want) {
		t.Errorf("loaded config = %+v, want %+v", loaded, want)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("temporary file still exists after a successful save (stat error = %v)", err)
	}
}

func TestSaveConfigFailedRenameLeavesNoTemporaryFile(t *testing.T) {
	// A non-empty directory at the target path makes the final rename fail.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.Mkdir(path, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(path, "keep"), []byte("x"), 0600); err != nil {
		t.Fatalf("write: %v", err)
	}

	if err := SaveConfig(path, &FullConfig{}); err == nil {
		t.Fatal("SaveConfig succeeded, want an error because the target is a directory")
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("temporary file left behind after a failed save (stat error = %v)", err)
	}
}
