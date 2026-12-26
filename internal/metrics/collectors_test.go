package metrics

import (
	"testing"
	"time"
)

// Fails with -race if the collector writes without synchronization.
func TestProxyResourcesCanBeReadWhileCollected(t *testing.T) {
	m := NewMetrics()
	collector := NewProxyResourceCollector(m, time.Hour)
	collected := make(chan struct{})
	go func() {
		defer close(collected)
		collector.collect()
	}()
	for {
		response := m.ToSystemMetricsResponse()
		select {
		case <-collected:
			if m.ToSystemMetricsResponse().Goroutines == 0 {
				t.Error("nothing was collected")
			}
			return
		default:
			if response.CpuPercent < 0 || response.CpuPercent > 100 {
				t.Fatalf("cpu = %v", response.CpuPercent)
			}
			time.Sleep(time.Millisecond)
		}
	}
}
