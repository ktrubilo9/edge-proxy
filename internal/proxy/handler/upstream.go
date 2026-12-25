package handler

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ktrubilo9/tryout/internal/config"
)

const copyBufferSize = 32 << 10

var copyBuffers = sync.Pool{
	New: func() any {
		buf := make([]byte, copyBufferSize)
		return &buf
	},
}

// upstreamTimeoutError reports that a backend made no progress in time. It
// implements net.Error so callers can treat it like any other network timeout.
type upstreamTimeoutError struct{}

func (upstreamTimeoutError) Error() string {
	return "backend made no progress before the response timeout"
}
func (upstreamTimeoutError) Timeout() bool   { return true }
func (upstreamTimeoutError) Temporary() bool { return true }

// upstreamWatchdog cancels an exchange when the backend stalls. It limits each
// wait for the backend rather than the whole exchange, so a long download or an
// event stream may run for as long as it keeps making progress. Time spent
// waiting for the client never counts against the backend.
type upstreamWatchdog struct {
	limit  time.Duration
	cancel context.CancelCauseFunc

	mu              sync.Mutex
	timer           *time.Timer
	responseStarted bool
}

func newUpstreamWatchdog(limit time.Duration, cancel context.CancelCauseFunc) *upstreamWatchdog {
	return &upstreamWatchdog{
		limit:  limit,
		cancel: cancel,
		timer:  time.AfterFunc(limit, func() { cancel(upstreamTimeoutError{}) }),
	}
}

// pauseUpload and resumeUpload bracket reads from the client. The transport can
// keep reading the request body after the backend has already responded, so they
// must not touch the timer once it belongs to the response.
func (w *upstreamWatchdog) pauseUpload() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.responseStarted {
		w.timer.Stop()
	}
}

func (w *upstreamWatchdog) resumeUpload() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.responseStarted {
		w.timer.Reset(w.limit)
	}
}

// disarm stops the clock and hands it over from the upload to the response.
func (w *upstreamWatchdog) disarm() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.responseStarted = true
	w.timer.Stop()
}

func (w *upstreamWatchdog) armResponse() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.timer.Reset(w.limit)
}

func (w *upstreamWatchdog) stop() {
	w.disarm()
	w.cancel(nil)
}

// clientBody is the client's request body as seen by the upstream transport.
//
// It remembers read failures so that a client which disconnects during an upload
// is not mistaken for a failing backend. Its Close also abandons an unfinished
// upload instead of draining it as the server's body would: otherwise a slow
// client could not receive an error until it had sent much more data.
type clientBody struct {
	body       io.Reader
	controller *http.ResponseController
	watchdog   *upstreamWatchdog

	readMu   sync.Mutex // held while reading from the client
	closed   atomic.Bool
	finished atomic.Bool
	failed   atomic.Bool
}

func (b *clientBody) Read(p []byte) (int, error) {
	b.readMu.Lock()
	defer b.readMu.Unlock()
	if b.closed.Load() {
		return 0, http.ErrBodyReadAfterClose
	}

	b.watchdog.pauseUpload()
	n, err := b.body.Read(p)
	b.watchdog.resumeUpload()

	switch {
	case err == io.EOF:
		b.finished.Store(true)
	case err != nil && !b.closed.Load():
		b.failed.Store(true)
	}
	return n, err
}

// Close returns once no read is in progress, because the transport may outlive
// the handler and must not touch the connection after the server reclaims it.
func (b *clientBody) Close() error {
	b.closed.Store(true)
	if !b.finished.Load() {
		// Interrupts a blocked read and keeps the server from draining the rest.
		// The connection cannot be reused; see closeUnfinishedUpload.
		_ = b.controller.SetReadDeadline(time.Now())
	}
	b.readMu.Lock()
	defer b.readMu.Unlock()
	return nil
}

// closeUnfinishedUpload must run before the response headers are written. It
// tells the server to answer right away and close the connection afterwards,
// rather than first reading the rest of an upload nobody needs.
func (b *clientBody) closeUnfinishedUpload(header http.Header) {
	if !b.finished.Load() {
		header.Set("Connection", "close")
	}
}

// upstreamBody is a backend response body. The exchange stays open until Close,
// which is when the backend stops counting as busy.
type upstreamBody struct {
	io.ReadCloser
	ctx      context.Context
	watchdog *upstreamWatchdog
	release  func()
	once     sync.Once
}

func (b *upstreamBody) Read(p []byte) (int, error) {
	b.watchdog.armResponse()
	n, err := b.ReadCloser.Read(p)
	b.watchdog.disarm()
	if err != nil && err != io.EOF && isUpstreamTimeout(b.ctx) {
		err = upstreamTimeoutError{}
	}
	return n, err
}

func (b *upstreamBody) Close() error {
	err := b.ReadCloser.Close()
	b.once.Do(func() {
		b.watchdog.stop()
		b.release()
	})
	return err
}

func isUpstreamTimeout(ctx context.Context) bool {
	_, ok := context.Cause(ctx).(upstreamTimeoutError)
	return ok
}

// copyResponse streams the backend body to the client, flushing every chunk so
// that server-sent events and other incremental responses are not held back.
// Read and write errors are returned separately because they blame different
// peers.
func copyResponse(w http.ResponseWriter, resp *http.Response) (written int64, readErr, writeErr error) {
	controller := http.NewResponseController(w)
	if resp.ContentLength < 0 {
		// The first chunk may be far away; let the client see the headers now.
		_ = controller.Flush()
	}

	bufPtr := copyBuffers.Get().(*[]byte)
	defer copyBuffers.Put(bufPtr)
	buf := *bufPtr

	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			m, wErr := w.Write(buf[:n])
			written += int64(m)
			if wErr != nil {
				return written, nil, wErr
			}
			_ = controller.Flush()
		}
		if err == io.EOF {
			return written, nil, nil
		}
		if err != nil {
			return written, err, nil
		}
	}
}

// upstreamURL maps a client URL onto a backend. It works on the escaped path:
// decoding first would turn an encoded slash (%2F) into a path separator and
// make the backend see a different resource.
func upstreamURL(target, original *url.URL, route *config.PathRoute) (*url.URL, error) {
	path := original.EscapedPath()
	if route != nil && route.StripPrefix {
		path = stripRoutePrefix(path, route.Path)
	}

	if base := strings.TrimRight(target.EscapedPath(), "/"); base != "" {
		if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		path = base + path
	}

	decoded, err := url.PathUnescape(path)
	if err != nil {
		return nil, err
	}

	out := *original
	out.Scheme = target.Scheme
	out.Host = target.Host
	out.Path = decoded
	out.RawPath = path
	return &out, nil
}

// stripRoutePrefix removes a matched route prefix from an escaped path. The
// route was matched against the decoded path, so "/%61pi/x" also has the prefix
// "/api": count decoded bytes instead of comparing strings.
func stripRoutePrefix(escapedPath string, routePrefix string) string {
	rest := escapedPath
	for i := 0; i < len(routePrefix) && rest != ""; i++ {
		if rest[0] == '%' && len(rest) >= 3 {
			rest = rest[3:]
		} else {
			rest = rest[1:]
		}
	}
	if !strings.HasPrefix(rest, "/") {
		return "/" + rest
	}
	return rest
}
