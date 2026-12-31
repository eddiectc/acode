package tui

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/eddiectc/aharness/agent"
	"github.com/eddiectc/aharness/model"
)

func TestResponseMetricsCache(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		usage model.Usage
		want  string
	}{
		{"reads and writes", model.Usage{InputTokens: 3100, CachedInputTokens: 2000, CacheWriteInputTokens: 250, Reported: true}, "65%"},
		{"writes are not hits", model.Usage{InputTokens: 1200, CacheWriteInputTokens: 1200, Reported: true}, "0%"},
		{"zero input", model.Usage{OutputTokens: 2, Reported: true}, ""},
		{"unreported", model.Usage{InputTokens: 1200}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := newTestApp(t, newManualHost())
			startTestRun(t, app, "check caching")
			deliver(app, agent.ResponseCompleted{Usage: tc.usage})
			line := ansi.Strip(app.statusLine())
			if got := strings.Contains(line, "cache "); got != (tc.want != "") || tc.want != "" && !strings.Contains(line, "cache "+tc.want) {
				t.Errorf("status for %+v = %q, want cache rate %q", tc.usage, line, tc.want)
			}
		})
	}
}

func TestLiveResponseMetrics(t *testing.T) {
	t.Parallel()
	app := newTestApp(t, newManualHost())
	app.headless = false
	startTestRun(t, app, "measure a stream")
	press(t, app, "ctrl+x")
	started := time.Unix(1, 0)
	at := func(after time.Duration, ev agent.DisplayEvent) tea.Cmd {
		return updateApp(t, app, displayEventMsg{run: app.run.number, msg: displayMsg{ev: ev, at: started.Add(after)}})
	}
	status := func() string { return ansi.Strip(app.statusLine()) }
	at(0, agent.ModelStarted{Turn: 1, Attempt: 1})
	at(time.Second, agent.ModelStarted{Turn: 1, Attempt: 1})
	at(1100*time.Millisecond, agent.TextDelta{})
	if got := status(); strings.Contains(got, "ttft") {
		t.Errorf("empty delta reported timing: %q", got)
	}
	at(2200*time.Millisecond, agent.ReasoningDelta{Text: "thinking"})
	at(2500*time.Millisecond, agent.TextDelta{Text: "answer"})
	if got := status(); !strings.Contains(got, "live ttft ~1.2s") || strings.Contains(got, "tok/s") {
		t.Errorf("streaming status = %q, want provisional first reasoning delta and no throughput", got)
	}
	if got := strings.Join(app.overlay.help, "\n"); !strings.Contains(got, "live ttft:  ~1.2s") {
		t.Errorf("open details did not update during streaming: %s", got)
	}
	usage := model.Usage{InputTokens: 3100, CachedInputTokens: 2000, CacheWriteInputTokens: 250, OutputTokens: 91, Reported: true}
	read := at(3*time.Second, agent.ResponseCompleted{Turn: 1, Text: "answer", Usage: usage,
		Streamed: true, Latency: 2 * time.Second, FirstTokenLatency: 1100 * time.Millisecond,
		CumulativeTurns: 1, ContextTokens: usage.Total()})
	result := agent.Result{Status: agent.StopCompleted, CumulativeTurns: 1, ContextTokens: usage.Total()}
	finishRun(t, app, result)
	updateApp(t, app, read())
	if got := status(); !strings.Contains(got, "cache 65% · idle · ttft 1.1s · 45.5 tok/s") {
		t.Errorf("finished status = %q, want recorded timing and cache metrics", got)
	}
	for _, want := range []string{"2.0k read (65%)", "cache writes: 250", "latency:    2s", "45.5 tok/s"} {
		if got := strings.Join(app.overlay.help, "\n"); !strings.Contains(got, want) {
			t.Errorf("finished details missing %q: %s", want, got)
		}
	}

	app.setSize(40, 24)
	if got := status(); !strings.Contains(got, "ctx 3.2k/200.0k · cache 65% · idle") || strings.Contains(got, "ttft") || ansi.StringWidth(got) > 40 {
		t.Errorf("narrow status = %q, want complete context/cache/state and no timing", got)
	}
	app.notice = "interrupt requested"
	if got := status(); !strings.Contains(got, "interrupt requested · ctx 3.2k · idle") || ansi.StringWidth(got) > 40 {
		t.Errorf("narrow status with notice = %q, want action feedback and complete context/state", got)
	}
	app.setSize(80, 24)
	press(t, app, "esc")
	startTestRun(t, app, "measure a buffered response")
	at(4*time.Second, agent.ModelStarted{Turn: 2, Attempt: 1})
	if got := status(); !strings.Contains(got, "cache 65%") || !strings.Contains(got, "45.5 tok/s") {
		t.Errorf("next model start lost the latest completed metrics: %q", got)
	}
	// The SDK can synthesize a display delta after a buffered call. Its
	// completion must not treat that delta or SDK timing as streaming TTFT.
	at(4500*time.Millisecond, agent.TextDelta{Text: "interrupted"})
	at(4800*time.Millisecond, agent.ModelStarted{Turn: 2, Attempt: 1})
	at(5*time.Second, agent.TextDelta{Text: "buffered"})
	if got := status(); !strings.Contains(got, "cache 65%") || !strings.Contains(got, "live ttft ~200ms") {
		t.Errorf("restarted status = %q, want prior cache distinguished from new attempt timing", got)
	}
	at(5*time.Second, agent.ResponseCompleted{Turn: 2, Text: "buffered", Latency: time.Second, FirstTokenLatency: time.Second,
		Usage: model.Usage{OutputTokens: 11, Reported: true}})
	if got := status(); strings.Contains(got, "ttft") || strings.Contains(got, "cache") || !strings.Contains(got, "11.0 tok/s") {
		t.Errorf("buffered status = %q, want only throughput", got)
	}
}

func TestResponseMetricsFromHistory(t *testing.T) {
	t.Parallel()
	host := newManualHost()
	host.history = []agent.HistoryItem{
		{Kind: agent.HistoryAssistant, Text: "earlier answer", Usage: model.Usage{InputTokens: 5, Reported: true}, Latency: time.Second},
		// A response with just a tool call still counts as the latest response.
		{Kind: agent.HistoryAssistant, Usage: model.Usage{InputTokens: 100, CachedInputTokens: 50, OutputTokens: 5, Reported: true},
			Latency: 2 * time.Second, FirstTokenLatency: 700 * time.Millisecond},
		{Kind: agent.HistoryTool, Name: "read_file"},
	}
	app := newTestApp(t, host)
	app.headless = false
	press(t, app, "ctrl+x")
	for _, want := range []string{"cache 50%", "2.5 tok/s", "latency:    2s", "first output: 700ms"} {
		got := app.statusLine() + "\n" + strings.Join(app.overlay.help, "\n")
		if !strings.Contains(got, want) || strings.Contains(got, "ttft") {
			t.Errorf("resumed metrics missing %q or incorrectly labeling TTFT: %s", want, got)
		}
	}
	app.applySessionSnapshot(SessionSnapshot{Info: host.info, History: []agent.HistoryItem{
		{Kind: agent.HistoryAssistant, Usage: model.Usage{OutputTokens: 5, Reported: true}},
	}})
	if got := app.statusLine(); strings.Contains(got, "cache ") || strings.Contains(got, "tok/s") {
		t.Errorf("session switch kept stale metrics or inferred throughput with no latency: %q", got)
	}
}

func TestFirstDeltaTimingUsesEventArrival(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		app := newTestApp(t, newManualHost())
		app.headless = false
		_, call := startTestRun(t, app, "measure before draining the UI queue")
		emit := func(ev agent.DisplayEvent) {
			t.Helper()
			if err := call.display(ev); err != nil {
				t.Fatalf("emit %T: %v", ev, err)
			}
		}
		emit(agent.ResponseCompleted{Usage: model.Usage{InputTokens: 100_000, CachedInputTokens: 100_000, Reported: true}, ContextTokens: 100_000})
		emit(agent.ModelStarted{Turn: 2, Attempt: 1})
		synctest.Sleep(200 * time.Millisecond)
		emit(agent.TextDelta{Text: "first token"})
		synctest.Sleep(3 * time.Second)
		for range 3 {
			updateApp(t, app, app.waitDisplayCmd()())
		}
		if got := app.statusLine(); !strings.Contains(got, "live ttft ~200ms") {
			t.Errorf("queued timing = %q, want 200ms from callback arrival rather than UI consumption", got)
		}
		app.setSize(40, 24)
		app.run.contextTokens = 999_950
		press(t, app, "ctrl+p")
		if got := ansi.Strip(app.statusLine()); !strings.Contains(got, "model busy · ctx 1000.0k · streaming") {
			t.Errorf("minimum-width status = %q, want complete action feedback and context/state", got)
		}
	})
}

func TestNarrowStatusDropsTimingBeforeCache(t *testing.T) {
	t.Parallel()
	app := newTestApp(t, newManualHost())
	app.headless = false
	app.setSize(54, 24)
	startTestRun(t, app, "check status priorities")
	deliver(app, agent.ResponseCompleted{
		Usage:         model.Usage{InputTokens: 100_000, CachedInputTokens: 100_000, Reported: true},
		ContextTokens: 100_000, Streamed: true, FirstTokenLatency: time.Second,
	})
	app.notice = "raw rendering"
	if got := ansi.Strip(app.statusLine()); !strings.Contains(got, "raw rendering · ctx 100.0k/200.0k · running") || strings.Contains(got, "ttft") {
		t.Errorf("narrow status = %q, want complete notice and no timing when cache cannot fit", got)
	}
}
