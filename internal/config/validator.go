package config

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

const (
	maxHealthWorkers = 1024

	minHealthIntervalMs = 100
	maxHealthIntervalMs = 3600000

	maxHealthTimeoutMs = 60000
)

func ValidateConfig(cfg *FullConfig) error {
	if cfg == nil {
		return fmt.Errorf("config cannot be nil")
	}

	var errs []error
	add := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}

	if cfg.Server.ProxyPort < 1 || cfg.Server.ProxyPort > 65535 {
		add(fmt.Errorf("invalid proxy port: %d", cfg.Server.ProxyPort))
	}
	if cfg.Server.AdminGrpcPort < 1 || cfg.Server.AdminGrpcPort > 65535 {
		add(fmt.Errorf("invalid admin grpc port: %d", cfg.Server.AdminGrpcPort))
	}

	backendIDs := make(map[string]struct{}, len(cfg.Backends))
	backendURLs := make(map[string]struct{}, len(cfg.Backends))
	enabledBackends := 0
	backendsOK := len(cfg.Backends) > 0
	// backendIDsKnown is false only when some backend has no id at all, so the
	// set of ids is incomplete and unknown-backend checks could mislead.
	backendIDsKnown := backendsOK
	if !backendsOK {
		add(fmt.Errorf("no backends configured"))
	}

	for _, backend := range cfg.Backends {
		if backend == nil {
			add(fmt.Errorf("backend config cannot be nil"))
			backendsOK = false
			backendIDsKnown = false
			continue
		}
		usable := true
		duplicateID := false
		if backend.Id == "" {
			add(fmt.Errorf("backend id cannot be empty"))
			usable = false
			backendIDsKnown = false
		} else if _, exists := backendIDs[backend.Id]; exists {
			duplicateID = true
		} else {
			// The id is known even if the rest of the backend is wrong.
			backendIDs[backend.Id] = struct{}{}
		}
		if backend.URL == "" {
			add(fmt.Errorf("backend URL cannot be empty"))
			usable = false
		} else if strings.HasPrefix(backend.URL, "env:") {
			add(fmt.Errorf("backend %s URL uses an unsupported env placeholder; use a concrete URL", backend.Id))
			usable = false
		} else if parsed, err := url.Parse(backend.URL); err != nil || parsed.Scheme == "" || parsed.Host == "" {
			add(fmt.Errorf("invalid backend URL: %s", backend.URL))
			usable = false
		} else if parsed.Scheme != "http" && parsed.Scheme != "https" {
			add(fmt.Errorf("unsupported backend URL scheme: %s", parsed.Scheme))
			usable = false
		}
		if !usable {
			backendsOK = false
			continue
		}

		if duplicateID {
			add(fmt.Errorf("duplicate backend id: %s", backend.Id))
			backendsOK = false
			continue
		}
		backendIDs[backend.Id] = struct{}{}

		if _, exists := backendURLs[backend.URL]; exists {
			add(fmt.Errorf("duplicate backend URL: %s", backend.URL))
		} else {
			backendURLs[backend.URL] = struct{}{}
		}

		if backend.Weight <= 0 {
			add(fmt.Errorf("backend %s weight must be positive", backend.URL))
		}

		if backend.Enabled {
			enabledBackends++
		}
	}

	// "None enabled" would only restate that a backend entry was rejected.
	if backendsOK && enabledBackends == 0 {
		add(fmt.Errorf("at least one backend must be enabled"))
	}

	if cfg.Logging.BufferSize < 0 {
		add(fmt.Errorf("logging buffer size cannot be negative"))
	}

	if cfg.Logging.Level != "" {
		switch strings.ToLower(cfg.Logging.Level) {
		case "debug", "info", "warn", "error":
		default:
			add(fmt.Errorf("invalid logging level: %s", cfg.Logging.Level))
		}
	}

	allowedStrategies := map[string]struct{}{
		"least-connections": {},
		"random-two":        {},
		"adaptive":          {},
	}

	if _, ok := allowedStrategies[cfg.LoadBalancer.Strategy]; !ok {
		add(fmt.Errorf("invalid load balancer strategy: %s", cfg.LoadBalancer.Strategy))
	}

	add(validateHealthCheckConfig(cfg.HealthCheck))

	if cfg.Timeouts.ConnectTimeoutMs <= 0 ||
		cfg.Timeouts.ResponseTimeoutMs <= 0 ||
		cfg.Timeouts.KeepAliveTimeoutMs <= 0 ||
		cfg.Timeouts.IdleConnTimeoutMs <= 0 {
		add(fmt.Errorf("timeouts must be positive"))
	}

	domains := make(map[string]struct{}, len(cfg.VirtualHosts))
	policyIDs := make(map[string]struct{}, len(cfg.Security.Policies))
	policiesOK := true

	for _, policy := range cfg.Security.Policies {
		if policy.Id == "" {
			add(fmt.Errorf("security policy id cannot be empty"))
			policiesOK = false
			continue
		}
		if _, exists := policyIDs[policy.Id]; exists {
			add(fmt.Errorf("duplicate security policy id: %s", policy.Id))
			policiesOK = false
			continue
		}
		policyIDs[policy.Id] = struct{}{}

		if policy.RateLimiting.Enabled {
			if policy.RateLimiting.RatePerIP <= 0 {
				add(fmt.Errorf("rate_per_ip must be positive for security policy %s", policy.Id))
			}
			if policy.RateLimiting.Burst <= 0 {
				add(fmt.Errorf("burst must be positive for security policy %s", policy.Id))
			}
			if policy.RateLimiting.WindowSec <= 0 {
				add(fmt.Errorf("window_sec must be positive for security policy %s", policy.Id))
			}
		}
	}

	for _, vhost := range cfg.VirtualHosts {
		domainKey := NormalizeHost(vhost.Domain)
		if domainKey == "" {
			add(fmt.Errorf("virtual host domain cannot be empty"))
			continue
		}
		if _, exists := domains[domainKey]; exists {
			add(fmt.Errorf("duplicate virtual host domain: %s", vhost.Domain))
		} else {
			domains[domainKey] = struct{}{}
		}

		if len(vhost.BackendIDs) == 0 && len(vhost.PathRoutes) == 0 {
			add(fmt.Errorf("virtual host %s must define backends or path routes", vhost.Domain))
		}

		if policiesOK {
			if _, ok := policyIDs[vhost.SecurityPolicyID]; !ok {
				add(fmt.Errorf("virtual host %s references unknown security policy: %s", vhost.Domain, vhost.SecurityPolicyID))
			}
		}

		reportedBackend := make(map[string]struct{})
		reportUnknownBackend := func(id string, err error) {
			if _, ok := backendIDs[id]; ok {
				return
			}
			if _, seen := reportedBackend[id]; seen {
				return
			}
			reportedBackend[id] = struct{}{}
			add(err)
		}
		// A rejected backend id would otherwise be repeated for every route.
		if backendIDsKnown {
			for _, backendID := range vhost.BackendIDs {
				reportUnknownBackend(backendID, fmt.Errorf("virtual host %s references unknown backend: %s", vhost.Domain, backendID))
			}
		}

		seenRoutes := make(map[string]struct{}, len(vhost.PathRoutes))
		for _, route := range vhost.PathRoutes {
			if route.Path == "" {
				add(fmt.Errorf("path route path cannot be empty for virtual host %s", vhost.Domain))
				continue
			}
			if !strings.HasPrefix(route.Path, "/") {
				add(fmt.Errorf("path route %s on virtual host %s must start with /", route.Path, vhost.Domain))
				continue
			}
			if len(route.Path) > 1 && strings.HasSuffix(route.Path, "/") {
				suggested := strings.TrimRight(route.Path, "/")
				if suggested == "" {
					suggested = "/"
				}
				add(fmt.Errorf("path route %s on virtual host %s must not end with / (use %s)", route.Path, vhost.Domain, suggested))
			}
			if _, exists := seenRoutes[route.Path]; exists {
				add(fmt.Errorf("duplicate path route %s on virtual host %s", route.Path, vhost.Domain))
			} else {
				seenRoutes[route.Path] = struct{}{}
			}
			if len(route.BackendIDs) == 0 && len(vhost.BackendIDs) == 0 {
				add(fmt.Errorf("path route %s on virtual host %s must define backend_ids when the virtual host has no default backends", route.Path, vhost.Domain))
			}

			if backendIDsKnown {
				for _, backendID := range route.BackendIDs {
					reportUnknownBackend(backendID, fmt.Errorf("path route %s on virtual host %s references unknown backend: %s", route.Path, vhost.Domain, backendID))
				}
			}
		}
	}

	return errors.Join(errs...)
}

func validateHealthCheckConfig(cfg HealthCheckConfig) error {
	if !cfg.Enabled {
		return nil
	}

	var errs []error
	add := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}

	if cfg.Probe.Type == "" {
		add(fmt.Errorf("health probe type cannot be empty"))
	} else if !strings.EqualFold(cfg.Probe.Type, "http") {
		add(fmt.Errorf("unsupported health probe type: %s", cfg.Probe.Type))
	}

	if cfg.Probe.Path == "" {
		add(fmt.Errorf("health probe path cannot be empty"))
	} else if !strings.HasPrefix(cfg.Probe.Path, "/") {
		add(fmt.Errorf("health probe path must start with /"))
	}

	if cfg.Probe.Method == "" {
		add(fmt.Errorf("health probe method cannot be empty"))
	}

	if cfg.Probe.TimeoutMs <= 0 {
		add(fmt.Errorf("health probe timeout must be positive"))
	} else if cfg.Probe.TimeoutMs > maxHealthTimeoutMs {
		add(fmt.Errorf("health probe timeout cannot exceed %dms", maxHealthTimeoutMs))
	}

	intervalOK := true
	if cfg.Schedule.IntervalMs < minHealthIntervalMs {
		add(fmt.Errorf("health check interval cannot be less than %dms", minHealthIntervalMs))
		intervalOK = false
	} else if cfg.Schedule.IntervalMs > maxHealthIntervalMs {
		add(fmt.Errorf("health check interval cannot exceed %dms", maxHealthIntervalMs))
		intervalOK = false
	}

	if cfg.Schedule.JitterMs < 0 {
		add(fmt.Errorf("health check jitter cannot be negative"))
	} else if intervalOK && cfg.Schedule.JitterMs >= cfg.Schedule.IntervalMs {
		add(fmt.Errorf("health check jitter must be smaller than interval"))
	}

	workersOK := true
	if cfg.Concurrency.Workers < 1 {
		add(fmt.Errorf("health check workers must be positive"))
		workersOK = false
	} else if cfg.Concurrency.Workers > maxHealthWorkers {
		add(fmt.Errorf("health check workers cannot exceed %d", maxHealthWorkers))
	}

	if workersOK && cfg.Concurrency.QueueSize < cfg.Concurrency.Workers {
		add(fmt.Errorf("health check queue size must be >= workers"))
	}

	if cfg.Thresholds.Healthy < 1 {
		add(fmt.Errorf("healthy threshold must be positive"))
	}

	if cfg.Thresholds.Unhealthy < 1 {
		add(fmt.Errorf("unhealthy threshold must be positive"))
	}

	if len(cfg.Probe.SuccessCodes) == 0 {
		add(fmt.Errorf("health probe success codes cannot be empty"))
	} else {
		for _, code := range cfg.Probe.SuccessCodes {
			if code < 100 || code > 599 {
				add(fmt.Errorf("invalid health probe success code: %d", code))
			}
		}
	}

	if cfg.Recovery.Backoff.Enabled {
		initialOK := cfg.Recovery.Backoff.InitialMs > 0
		if !initialOK {
			add(fmt.Errorf("backoff initial duration must be positive"))
		} else if cfg.Recovery.Backoff.MaxMs < cfg.Recovery.Backoff.InitialMs {
			add(fmt.Errorf("backoff max duration must be >= initial duration"))
		}

		if cfg.Recovery.Backoff.Multiplier < 1 {
			add(fmt.Errorf("backoff multiplier must be >= 1"))
		}
	}

	if cfg.Transport.MaxIdleConns < 1 {
		add(fmt.Errorf("max idle connections must be positive"))
	}

	if cfg.Transport.MaxIdleConnsPerHost < 1 {
		add(fmt.Errorf("max idle connections per host must be positive"))
	}

	if cfg.Transport.MaxConnsPerHost < 1 {
		add(fmt.Errorf("max connections per host must be positive"))
	}

	if cfg.Transport.KeepAliveMs <= 0 {
		add(fmt.Errorf("keep alive duration must be positive"))
	}

	return errors.Join(errs...)
}
