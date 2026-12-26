package health

import (
	"github.com/ktrubilo9/tryout/internal/config"
	"github.com/ktrubilo9/tryout/internal/proxy/runtime"
)

type HealthRuntime interface {
	GetBackendWithStatus(id string) (*config.BackendConfig, *runtime.BackendStatus)
	GetBackends() []*config.BackendConfig
	GetHealthConfig() config.HealthCheckConfig
	GetBackendStatus(id string) (*runtime.BackendStatus, bool)
}
