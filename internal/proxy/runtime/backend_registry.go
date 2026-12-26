package runtime

import (
	"sync"

	"github.com/ktrubilo9/tryout/internal/config"
)

// BackendRegistry keeps the health of the backends across configuration updates.
type BackendRegistry struct {
	mu      sync.RWMutex
	entries map[string]registeredBackend
}

// registeredBackend is a status together with what it was measured for.
type registeredBackend struct {
	status  *BackendStatus
	url     string
	enabled bool
}

func NewBackendRegistry() *BackendRegistry {
	return &BackendRegistry{
		entries: make(map[string]registeredBackend),
	}
}

func (br *BackendRegistry) Get(id string) (*BackendStatus, bool) {
	if br == nil {
		return nil, false
	}

	br.mu.RLock()
	defer br.mu.RUnlock()

	entry, ok := br.entries[id]
	return entry.status, ok
}

// Reconcile returns the statuses for the next runtime state. A backend that moved
// to another URL or was enabled again gets a new status, as the old one says
// nothing about it. The old status is left alone: states published earlier, and
// requests and probes that still use them, share it.
func (br *BackendRegistry) Reconcile(backends []*config.BackendConfig) map[string]*BackendStatus {
	if br == nil {
		return nil
	}

	br.mu.Lock()
	defer br.mu.Unlock()

	next := make(map[string]registeredBackend, len(backends))
	statuses := make(map[string]*BackendStatus, len(backends))
	for _, backend := range backends {
		if backend == nil {
			continue
		}

		entry, ok := br.entries[backend.Id]
		if !ok || entry.url != backend.URL || (backend.Enabled && !entry.enabled) {
			entry.status = &BackendStatus{}
		}
		entry.url, entry.enabled = backend.URL, backend.Enabled

		next[backend.Id] = entry
		statuses[backend.Id] = entry.status
	}

	br.entries = next
	return statuses
}
