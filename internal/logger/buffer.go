package logger

import (
	"io"
	"sync"
	"time"
)

const (
	bufferSize    = 32 << 10
	flushInterval = 200 * time.Millisecond
)

// buffer collects entries, because a write to the output for each of them costs
// noticeable throughput. It never drops any: when it is full, the caller waits for
// the write.
type buffer struct {
	out  io.Writer
	done chan struct{}

	mu      sync.Mutex
	pending []byte
	closed  bool
}

func newBuffer(out io.Writer) *buffer {
	b := &buffer{out: out, done: make(chan struct{})}
	go b.flushRegularly()
	return b
}

func (b *buffer) Write(entry []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pending = append(b.pending, entry...)
	if b.closed || len(b.pending) >= bufferSize {
		return len(entry), b.flush()
	}
	return len(entry), nil
}

// flush requires the lock. Entries that cannot be written are lost, as there is
// nowhere else to put them.
func (b *buffer) flush() error {
	if len(b.pending) == 0 {
		return nil
	}
	_, err := b.out.Write(b.pending)
	b.pending = b.pending[:0]
	return err
}

func (b *buffer) flushRegularly() {
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			b.mu.Lock()
			_ = b.flush()
			b.mu.Unlock()
		case <-b.done:
			return
		}
	}
}

// close writes what is left. Later entries are written directly.
func (b *buffer) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	close(b.done)
	_ = b.flush()
}
