package tui

import (
	"fmt"
	"math"
	"time"

	"github.com/eddiectc/aharness/agent"
	"github.com/eddiectc/aharness/model"
)

// responseMetrics holds one completed response, not the run totals. History
// exposes first-output timing but not whether it came from streaming.
type responseMetrics struct {
	usage       model.Usage
	latency     time.Duration
	firstOutput time.Duration
	streamed    bool
	estimated   bool
}

func (m *App) recordFirstDelta(at time.Time) {
	if m.headless || at.IsZero() || m.run.modelStarted.IsZero() || m.run.firstDelta != 0 {
		return
	}
	m.run.firstDelta = max(time.Nanosecond, at.Sub(m.run.modelStarted))
	m.refreshDetailsOverlay()
}

func (m *App) recordResponseMetrics(ev agent.ResponseCompleted) {
	m.response = responseMetrics{usage: ev.Usage, latency: ev.Latency, streamed: ev.Streamed}
	if ev.Streamed {
		m.response.firstOutput = ev.FirstTokenLatency
		if m.response.firstOutput == 0 && m.run.firstDelta > 0 {
			m.response.firstOutput = m.run.firstDelta
			m.response.estimated = true
		}
	}
	// The SDK may emit display deltas even for buffered responses. Only use
	// a provisional measurement as TTFT while waiting for the stream flag.
	m.run.modelStarted = time.Time{}
	m.run.firstDelta = 0
	m.refreshDetailsOverlay()
}

func (r responseMetrics) cacheRate() string {
	if !r.usage.Reported || r.usage.InputTokens <= 0 {
		return ""
	}
	return fmt.Sprintf("%.0f%%", math.Round(100*float64(r.usage.CachedInputTokens)/float64(r.usage.InputTokens)))
}

func (r responseMetrics) throughput() string {
	if r.latency <= 0 || r.usage.OutputTokens <= 0 {
		return ""
	}
	return fmt.Sprintf("%.1f tok/s", float64(r.usage.OutputTokens)/r.latency.Seconds())
}

func (m *App) responseTTFT() string {
	if m.headless {
		return ""
	}
	if m.run.firstDelta > 0 {
		return "~" + formatResponseTime(m.run.firstDelta)
	}
	if m.response.streamed && m.response.firstOutput > 0 {
		ttft := formatResponseTime(m.response.firstOutput)
		if m.response.estimated {
			return "~" + ttft
		}
		return ttft
	}
	return ""
}

func formatResponseTime(d time.Duration) string {
	if d < time.Millisecond {
		return "<1ms"
	}
	return d.Round(time.Millisecond).String()
}
