package runtime

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/ktrubilo9/tryout/internal/config"
	"github.com/ktrubilo9/tryout/internal/logger"
	"github.com/ktrubilo9/tryout/internal/trial"
)

// TrialRequest describes the trial an operator asks for.
type TrialRequest struct {
	Domain           string
	Path             string // configured path route, empty for the backends of the host
	BackendIDs       []string
	SharePercent     int
	Duration         time.Duration
	MaxErrorIncrease int // see trial.Definition
}

// StartTrial sends a share of a route's clients to other backends. The trial
// exists in memory only, so a restart ends it and nothing has to be undone.
func (rt *Runtime) StartTrial(req TrialRequest) (*trial.Run, error) {
	rt.updateMu.Lock()
	defer rt.updateMu.Unlock()

	now := time.Now()
	previous := rt.State()
	if running := previous.ActiveTrial(now); running != nil {
		return nil, fmt.Errorf("a running trial already exists: %s", running.ID)
	}

	vhost := previous.Snapshot.VirtualHostForHost(req.Domain)
	current, err := routeBackends(vhost, req.Domain, req.Path)
	if err != nil {
		return nil, err
	}
	for _, id := range req.BackendIDs {
		backend := previous.Snapshot.BackendsById[id]
		if backend == nil {
			return nil, fmt.Errorf("backend does not exist in config: %s", id)
		}
		if !backend.Enabled {
			return nil, fmt.Errorf("trial backend is disabled: %s", id)
		}
	}

	run, err := trial.Start(trial.Definition{
		Domain:            vhost.Domain,
		Path:              req.Path,
		CurrentBackendIDs: current,
		TrialBackendIDs:   req.BackendIDs,
		SharePercent:      req.SharePercent,
		Duration:          req.Duration,
		MaxErrorIncrease:  req.MaxErrorIncrease,
	}, now)
	if err != nil {
		return nil, err
	}
	if !previous.anyActive(req.BackendIDs) {
		return nil, errNoHealthyTrialBackend
	}

	next := *previous
	next.Trial = run
	rt.state.Store(&next)
	logger.Info("Trial started", trialFields(run))
	return run, nil
}

var errNoHealthyTrialBackend = errors.New("no trial backend is healthy")

// KeepTrial makes the tested backends the current ones and saves them. If that
// fails, the trial goes on unchanged.
func (rt *Runtime) KeepTrial(id string) error {
	return rt.applyUpdate(func() error {
		state := rt.State()
		run, err := state.trialByID(id)
		if err != nil {
			return err
		}
		now := time.Now()
		if !run.CanKeep(now) {
			return fmt.Errorf("trial cannot be kept, it ended: %s", run.Ended(now).Reason)
		}
		if !state.anyActive(run.TrialBackendIDs) {
			return errNoHealthyTrialBackend
		}
		if err := rt.Config.SetRouteBackends(run.Domain, run.Path, run.TrialBackendIDs); err != nil {
			return err
		}
		// Before the new configuration is published, so that applyUpdate does not
		// take it for a change made by someone else.
		run.Finish(trial.Kept, now)
		logger.Info("Trial kept", trialFields(run))
		return nil
	})
}

// StopTrial sends all clients to the current backends again.
func (rt *Runtime) StopTrial(id string) error {
	// Keeping a trial must not be interrupted between saving and finishing.
	rt.updateMu.Lock()
	defer rt.updateMu.Unlock()

	run, err := rt.State().trialByID(id)
	if err != nil {
		return err
	}
	now := time.Now()
	if end := run.Ended(now); end != nil {
		return fmt.Errorf("trial has already ended: %s", end.Reason)
	}
	if !run.Finish(trial.Stopped, now) {
		return fmt.Errorf("trial has already ended: %s", run.Ended(now).Reason)
	}
	logger.Info("Trial stopped", trialFields(run))
	return nil
}

// ActiveTrial returns the running trial, or nil.
func (state *RuntimeState) ActiveTrial(now time.Time) *trial.Run {
	if state.Trial == nil || state.Trial.Ended(now) != nil {
		return nil
	}
	return state.Trial
}

func (state *RuntimeState) trialByID(id string) (*trial.Run, error) {
	if state.Trial == nil || state.Trial.ID != id {
		return nil, fmt.Errorf("trial not found: %s", id)
	}
	return state.Trial, nil
}

func (state *RuntimeState) anyActive(backendIDs []string) bool {
	return slices.ContainsFunc(backendIDs, func(id string) bool {
		status, ok := state.BackendStatus(id)
		return ok && status.IsActive()
	})
}

// endOutdatedTrial ends a trial if an update changes what it compares. Updates
// are never refused because of a trial: an operator may need them urgently.
func endOutdatedTrial(run *trial.Run, previous, next *config.Snapshot) {
	if run == nil || sameTrialConditions(run, previous, next) {
		return
	}
	now := time.Now()
	run.Ended(now) // an expired trial ended because of that
	if run.Finish(trial.ConfigChanged, now) {
		logger.Info("Trial ended by a configuration change", trialFields(run))
	}
}

func sameTrialConditions(run *trial.Run, previous, next *config.Snapshot) bool {
	if previous.Raw.LoadBalancer != next.Raw.LoadBalancer || previous.Raw.Timeouts != next.Raw.Timeouts {
		return false
	}

	// All routes of the host count, as another one can take requests away from
	// the tested route.
	before, after := previous.VirtualHostForHost(run.Domain), next.VirtualHostForHost(run.Domain)
	if before == nil || after == nil ||
		!slices.Equal(before.BackendIDs, after.BackendIDs) ||
		!slices.EqualFunc(before.PathRoutes, after.PathRoutes, func(a, b config.PathRoute) bool {
			return a.Path == b.Path && a.StripPrefix == b.StripPrefix && slices.Equal(a.BackendIDs, b.BackendIDs)
		}) {
		return false
	}

	for _, id := range slices.Concat(run.CurrentBackendIDs, run.TrialBackendIDs) {
		a, b := previous.BackendsById[id], next.BackendsById[id]
		if a == nil || b == nil || *a != *b {
			return false
		}
	}
	return true
}

// routeBackends returns the backends a trial of the route would replace.
func routeBackends(vhost *config.VirtualHost, domain, path string) ([]string, error) {
	if vhost == nil {
		return nil, fmt.Errorf("virtual host does not exist in config: %s", domain)
	}
	if path == "" {
		if len(vhost.BackendIDs) == 0 {
			return nil, fmt.Errorf("virtual host %s has no backends of its own, name a path route", vhost.Domain)
		}
		return vhost.BackendIDs, nil
	}
	for _, route := range vhost.PathRoutes {
		if route.Path == path {
			if len(route.BackendIDs) == 0 {
				return nil, fmt.Errorf("path route %s uses the backends of the virtual host, start the trial without a path", path)
			}
			return route.BackendIDs, nil
		}
	}
	return nil, fmt.Errorf("path route not found: %s", path)
}

func trialFields(run *trial.Run) map[string]interface{} {
	return map[string]interface{}{
		"trial":         run.ID,
		"host":          run.Domain,
		"path_route":    run.Path,
		"backends":      run.TrialBackendIDs,
		"share_percent": run.SharePercent,
	}
}
