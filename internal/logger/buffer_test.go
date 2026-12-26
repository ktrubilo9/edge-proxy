package logger

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// recordingWriter remembers each write and fails the first ones.
type recordingWriter struct {
	mu       sync.Mutex
	failures int
	writes   []string
}

func (w *recordingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.failures > 0 {
		w.failures--
		return 0, errors.New("broken output")
	}
	w.writes = append(w.writes, string(p))
	return len(p), nil
}

func (w *recordingWriter) written() (text string, writes int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.Join(w.writes, ""), len(w.writes)
}

func TestBufferKeepsEveryEntry(t *testing.T) {
	const writers, entries = 8, 2000
	out := &recordingWriter{}
	b := newBuffer(out)
	var wg sync.WaitGroup
	for writer := range writers {
		wg.Go(func() {
			for i := range entries {
				_, _ = fmt.Fprintf(b, "entry %d of %d\n", i, writer)
			}
		})
	}
	wg.Wait()
	b.close()
	b.close() // closing again is harmless

	text, writes := out.written()
	seen := make(map[string]bool)
	for line := range strings.Lines(text) {
		seen[line] = true
	}
	if len(seen) != writers*entries {
		t.Errorf("%d different entries were written, want %d", len(seen), writers*entries)
	}
	if writes > writers*entries/10 {
		t.Errorf("%d writes for %d entries, so they were not collected", writes, writers*entries)
	}

	_, _ = b.Write([]byte("late\n"))
	if text, _ := out.written(); !strings.HasSuffix(text, "late\n") {
		t.Error("an entry after closing was not written")
	}
}

func TestBufferWritesWithoutFurtherEntries(t *testing.T) {
	out := &recordingWriter{failures: 1}
	b := newBuffer(out)
	t.Cleanup(b.close)

	waitUntilWritten := func(entry string) {
		t.Helper()
		_, _ = b.Write([]byte(entry))
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			b.mu.Lock()
			empty := len(b.pending) == 0
			b.mu.Unlock()
			if empty {
				return
			}
		}
		t.Fatalf("%q was not written in time", entry)
	}
	waitUntilWritten("lost\n")
	waitUntilWritten("next\n") // one failed write must not stop the log
	if text, _ := out.written(); text != "next\n" {
		t.Errorf("wrote %q", text)
	}
}
