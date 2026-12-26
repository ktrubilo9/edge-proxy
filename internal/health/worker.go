package health

import (
	"context"
	"sync"
)

type WorkerPool interface {
	Start()
	Stop()
	Submit(job HealthCheckJob) bool
}

type HealthCheckJob struct {
	BackendID string
	// Recheck asks for another check if one is already running, because the backend
	// changed after it started.
	Recheck bool
}

type WorkerFunc func(context.Context, HealthCheckJob)

// BoundedWorkerPool limits concurrent probes and coalesces checks for a backend
// while one is queued or running.
type BoundedWorkerPool struct {
	ctx    context.Context
	cancel context.CancelFunc
	worker WorkerFunc
	jobs   chan HealthCheckJob
	count  int

	startOnce sync.Once
	stopOnce  sync.Once
	wg        sync.WaitGroup

	mu sync.Mutex
	// pending holds the backends with a queued or running check. The value says
	// whether to check again once the running one ends.
	pending map[string]bool
	stopped bool
}

func NewBoundedWorkerPool(
	parent context.Context,
	workers int,
	queueSize int,
	worker WorkerFunc,
) *BoundedWorkerPool {
	ctx, cancel := context.WithCancel(parent)
	return &BoundedWorkerPool{
		ctx:     ctx,
		cancel:  cancel,
		worker:  worker,
		jobs:    make(chan HealthCheckJob, queueSize),
		count:   workers,
		pending: make(map[string]bool, queueSize),
	}
}

func (p *BoundedWorkerPool) Start() {
	p.startOnce.Do(func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.stopped {
			return
		}

		for range p.count {
			p.wg.Add(1)
			go p.run()
		}
	})
}

func (p *BoundedWorkerPool) Stop() {
	p.stopOnce.Do(func() {
		p.mu.Lock()
		p.stopped = true
		p.mu.Unlock()
		p.cancel()
		p.wg.Wait()
	})
}

// Submit is deliberately non-blocking. A full queue means the current cycle is
// skipped; the scheduler will try again rather than accumulating stale probes.
func (p *BoundedWorkerPool) Submit(job HealthCheckJob) bool {
	if job.BackendID == "" {
		return false
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped {
		return false
	}
	if _, exists := p.pending[job.BackendID]; exists {
		if job.Recheck {
			p.pending[job.BackendID] = true
		}
		return job.Recheck
	}
	p.pending[job.BackendID] = false

	select {
	case <-p.ctx.Done():
		delete(p.pending, job.BackendID)
		return false
	case p.jobs <- job:
		return true
	default:
		delete(p.pending, job.BackendID)
		return false
	}
}

func (p *BoundedWorkerPool) run() {
	defer p.wg.Done()
	for {
		if p.ctx.Err() != nil {
			return
		}

		select {
		case <-p.ctx.Done():
			return
		case job := <-p.jobs:
			p.begin(job.BackendID)
			p.worker(p.ctx, job)
			for p.checkAgain(job.BackendID) {
				p.worker(p.ctx, job)
			}
		}
	}
}

// begin forgets rechecks requested while the job was queued: it starts only now,
// so it sees the changed backend anyway.
func (p *BoundedWorkerPool) begin(backendID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pending[backendID] = false
}

// checkAgain ends a check, unless a recheck was requested in the meantime.
func (p *BoundedWorkerPool) checkAgain(backendID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pending[backendID] && p.ctx.Err() == nil {
		p.pending[backendID] = false
		return true
	}
	delete(p.pending, backendID)
	return false
}
