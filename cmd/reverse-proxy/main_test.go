package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeServer struct {
	startErr error
	stopping chan struct{}
	finished bool
}

func (s *fakeServer) Start() error {
	if s.startErr != nil {
		return s.startErr
	}
	<-s.stopping
	return nil
}

func (s *fakeServer) Stop(context.Context) error {
	close(s.stopping)
	time.Sleep(50 * time.Millisecond)
	s.finished = true
	return nil
}

func TestRunWaitsForShutdownToFinish(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	srv := &fakeServer{stopping: make(chan struct{})}
	cancel()

	if err := run(ctx, srv); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !srv.finished {
		t.Fatal("run returned before shutdown finished")
	}
}

func TestRunCheckConfig(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := runCheckConfig(nil, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "-check-config") {
		t.Fatalf("usage code=%d out=%q err=%q", code, out.String(), errOut.String())
	}

	valid := filepath.Join(t.TempDir(), "config.json")
	body := []byte(`{
		"backends": [{"id": "b", "url": "http://b", "weight": 1, "enabled": true}],
		"virtual_hosts": [{"domain": "app.local", "backend_ids": ["b"]}]
	}`)
	if err := os.WriteFile(valid, body, 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	out.Reset()
	errOut.Reset()
	if code := runCheckConfig([]string{valid}, &out, &errOut); code != 0 || errOut.Len() != 0 {
		t.Fatalf("valid code=%d out=%q err=%q", code, out.String(), errOut.String())
	}
	if !strings.Contains(out.String(), "configuration is valid") {
		t.Fatalf("stdout = %q", out.String())
	}

	invalid := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(invalid, []byte(`{"load_balancing":{"strategy":"round-robin"},"backends":[{"id":"b","url":"http://b","weight":1,"enabled":true}],"virtual_hosts":[{"domain":"app.local","backend_ids":["b"]}]}`), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	out.Reset()
	errOut.Reset()
	if code := runCheckConfig([]string{invalid}, &out, &errOut); code != 1 || !strings.Contains(errOut.String(), "round-robin") {
		t.Fatalf("invalid code=%d out=%q err=%q", code, out.String(), errOut.String())
	}
}

func TestRunReturnsStartError(t *testing.T) {
	want := errors.New("port in use")
	if err := run(context.Background(), &fakeServer{startErr: want}); !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}
