package tui

import (
	"bytes"
	"encoding/json/jsontext"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/charmbracelet/x/vt"

	"github.com/eddiectc/aharness/agent"
	"github.com/eddiectc/aharness/model"
)

// protocolGoldenDir stores one -ui-json line per kind.
const protocolGoldenDir = "testdata/protocol"

// updateProtocolGolden rewrites the stored lines from the current encoders.
var updateProtocolGolden = flag.Bool("update-protocol-golden", false,
	"rewrite the stored -ui-json protocol lines")

// goldenCase is one stored -ui-json line kind.
type goldenCase struct {
	name   string
	encode func(t *testing.T) []byte
}

// TestProtocolGoldenLines pins every -ui-json output line to a stored value in
// testdata/protocol. Each case encodes the line the driver writes and compares
// it to the stored line as canonical JSON: key order and whitespace are not
// part of the wire contract, every member name and value is, so a renamed,
// added, or dropped member fails.
//
// The fixtures supply fixed call IDs, run and sequence numbers, and sizes, so no
// timestamp or generated ID needs normalizing. An intentional protocol change
// re-records the lines with
//
//	go test ./internal/tui -run TestProtocolGoldenLines -update-protocol-golden
//
// and reviews the stored diff.
func TestProtocolGoldenLines(t *testing.T) {
	cases := []goldenCase{
		{
			// event: run_started.
			name: "run_started",
			encode: func(t *testing.T) []byte {
				return encodeGoldenEvent(t, EventRunStarted{
					Run: 3, Model: "claude-sonnet-4-5", Dialect: "openai-chat",
					ThinkingEffort: "high",
				})
			},
		},
		{
			// event: run_finished, with both cost estimates present.
			name: "run_finished",
			encode: func(t *testing.T) []byte {
				runCost, cost := int64(4200), int64(9800)
				return encodeGoldenEvent(t, EventRunFinished{
					Status: agent.StopCompleted, Reason: "completed after 2 turns",
					RunTurns:        2,
					RunUsage:        goldenUsage(),
					RunCostMicroUSD: &runCost,
					Turns:           5,
					Usage:           goldenUsage(),
					CostMicroUSD:    &cost,
				})
			},
		},
		{
			// event: tool_started for a delegate call. The task has not started,
			// so its turns, tokens, context, and cost are omitted rather than
			// encoded as zeros the app cannot vouch for.
			name: "tool_started",
			encode: func(t *testing.T) []byte {
				return encodeGoldenEvent(t, EventToolStarted{
					CallID:    "call_0001",
					Name:      "delegate",
					Arguments: `{"tasks":[{"agent":"explore","task":"find the renderer"}]}`,
					SubagentTasks: []SubagentTaskLine{
						{Agent: "explore", Intent: "find the renderer"},
					},
				})
			},
		},
		{
			// event: tool_finished for the delegate call above.
			name: "tool_finished",
			encode: func(t *testing.T) []byte {
				cost := int64(1500)
				return encodeGoldenEvent(t, EventToolFinished{
					CallID: "call_0001", Name: "delegate", OK: true, Code: "ok",
					SubagentTasks: []SubagentTaskLine{{
						Agent: "explore", Intent: "find the renderer", Session: "child_0007",
						Model: "claude-haiku-4", Effort: "low", Status: "completed",
						Turns: 2, ContextTokens: 18_400, InputTokens: 9_000, OutputTokens: 2_100,
						CostMicroUSD: &cost,
					}},
				})
			},
		},
		{
			// event: model_changed.
			name: "model_changed",
			encode: func(t *testing.T) []byte {
				return encodeGoldenEvent(t, EventModelChanged{
					Model: "gpt-5.1", Dialect: "openai-responses", ThinkingEffort: "max",
				})
			},
		},
		{
			// event: notice.
			name: "notice",
			encode: func(t *testing.T) []byte {
				return encodeGoldenEvent(t, EventNotice{
					Kind: "session", Text: "resumed session 7f3c",
				})
			},
		},
		{
			// event: error, the in-run error event.
			name: "event_error",
			encode: func(t *testing.T) []byte {
				return encodeGoldenEvent(t, EventError{
					Code: "provider_error", Message: "provider returned 503",
				})
			},
		},
		{
			// The protocol error line, not the event above.
			name: "error",
			encode: func(t *testing.T) []byte {
				return encodeGoldenValue(t, errorLine("timeout", "wait timed out; the run is still active"))
			},
		},
		{
			// UsageLine inside run_finished, stored once so its members are
			// read together.
			name: "usage",
			encode: func(t *testing.T) []byte {
				cost := int64(1700)
				return encodeGoldenValue(t, usageLineCost(goldenUsage(), &cost))
			},
		},
		{
			// The same line from a provider that reported no usage: the three
			// detail members and the cost are omitted, and reported states the
			// fact instead of leaving it to be inferred from their absence.
			name: "usage_unreported",
			encode: func(t *testing.T) []byte {
				return encodeGoldenValue(t, usageLine(model.Usage{}))
			},
		},
		{
			// A priced run that estimated to zero micro-USD. The cost pointer is
			// set, so omitzero keeps the member: only an unpriced run omits it.
			name: "usage_zero_cost",
			encode: func(t *testing.T) []byte {
				free := int64(0)
				return encodeGoldenValue(t, usageLineCost(goldenUsage(), &free))
			},
		},
		{
			// frame, including image metadata and coalesced style spans.
			name: "frame",
			encode: func(t *testing.T) []byte {
				emu := goldenEmulator(t)
				frame := captureFrame(emu, 7, StateTool, OverlayDetails, []imageRef{{
					path: "chart.png", alt: "chart", line: 2, col: 0, width: 4, height: 2,
					protocol: "glyph",
				}}, "truecolor", false, "glyph")
				data, ok := encodeFrame(frame)
				if !ok {
					t.Fatal("frame did not encode")
				}
				return data
			},
		},
		{
			name: "frame_response_status",
			encode: func(t *testing.T) []byte {
				app := newTestApp(t, newManualHost())
				startTestRun(t, app, "show response metrics")
				deliver(app, agent.ResponseCompleted{
					Usage: goldenUsage(), Streamed: true, Latency: 2 * time.Second,
					FirstTokenLatency: time.Second, CumulativeTurns: 1, ContextTokens: 4010,
				})
				emu := vt.NewSafeEmulator(app.width, 1)
				if _, err := emu.Write([]byte(app.statusLine())); err != nil {
					t.Fatalf("write the status line: %v", err)
				}
				frame := captureFrame(emu, 8, StateRunning, OverlayNone, nil, "truecolor", false, "glyph")
				data, ok := encodeFrame(frame)
				if !ok {
					t.Fatal("response status frame did not encode")
				}
				return data
			},
		},
		{
			// snapshot, the SVG of the same screen.
			name: "snapshot",
			encode: func(t *testing.T) []byte {
				emu := goldenEmulator(t)
				frame := captureFrame(emu, 7, StateTool, OverlayDetails, nil,
					"truecolor", false, "glyph")
				snapshot := SnapshotLine{
					V: protocolVersion, Type: "snapshot", Seq: frame.Seq,
					Width: frame.Width, Height: frame.Height, Format: "svg",
					SVG: snapshotSVG(emu, frame),
				}
				data, ok := encodeSnapshot(snapshot)
				if !ok {
					t.Fatal("snapshot did not encode")
				}
				return data
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := tc.encode(t)
			path := filepath.Join(protocolGoldenDir, tc.name+".json")
			if *updateProtocolGolden {
				writeGoldenFile(t, path, indentJSON(t, raw))
				return
			}
			stored, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v (run with -update to record it)", path, err)
			}
			got, want := canonicalLine(t, raw), canonicalLine(t, stored)
			if !bytes.Equal(got, want) {
				t.Fatalf("%s line does not match %s\n  got: %s\n want: %s",
					tc.name, path, indentJSON(t, raw), bytes.TrimRight(stored, "\n"))
			}
		})
	}
}

// goldenUsage fills every model.Usage member so the stored line carries all of
// them.
func goldenUsage() model.Usage {
	return model.Usage{
		InputTokens: 3_100, OutputTokens: 910, CachedInputTokens: 2_000,
		CacheWriteInputTokens: 250, ReasoningOutputTokens: 180, Reported: true,
	}
}

// goldenEmulator returns the fixed 20x4 screen the frame and snapshot goldens
// share.
func goldenEmulator(t *testing.T) *vt.SafeEmulator {
	t.Helper()
	emu := vt.NewSafeEmulator(20, 4)
	if _, err := emu.Write([]byte("\x1b[31mrun\x1b[0m \x1b[1;4mtool\x1b[0m 界\r\nidle")); err != nil {
		t.Fatalf("write to the emulator: %v", err)
	}
	return emu
}

// encodeGoldenEvent encodes one semantic event as the headless driver does.
func encodeGoldenEvent(t *testing.T, ev any) []byte {
	t.Helper()
	data, err := encodeEvent(ev)
	if err != nil {
		t.Fatalf("encode %T: %v", ev, err)
	}
	return data
}

// encodeGoldenValue encodes one protocol value with the driver's generic JSON
// encoder.
func encodeGoldenValue(t *testing.T, v any) []byte {
	t.Helper()
	data, err := encodeAny(v)
	if err != nil {
		t.Fatalf("encode %T: %v", v, err)
	}
	return data
}

// canonicalLine validates one protocol line and reduces it to its canonical
// form, so member order, spacing, and string escaping are not part of the
// comparison while a renamed, added, or dropped member is.
//
// Canonicalization formats every number through a float64, as RFC 8785
// requires, so two integers above 2^53 would compare equal. Every count and
// cost this protocol carries is far below that bound.
func canonicalLine(t *testing.T, data []byte) jsontext.Value {
	t.Helper()
	value := jsontext.Value(bytes.Clone(data))
	if err := value.Canonicalize(); err != nil {
		t.Fatalf("decode protocol line: %v\n%s", err, data)
	}
	return value
}

// indentJSON re-indents one encoded line and keeps the encoder's member order,
// so a stored diff shows the changed member and nothing else. Indentation is
// for readers only: the comparison above is on canonical values.
func indentJSON(t *testing.T, raw []byte) []byte {
	t.Helper()
	value := jsontext.Value(bytes.Clone(raw))
	if err := value.Indent(jsontext.WithIndent("  ")); err != nil {
		t.Fatalf("indent protocol line: %v", err)
	}
	return value
}

// writeGoldenFile stores one indented line with a trailing newline.
func writeGoldenFile(t *testing.T, path string, formatted []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, append(formatted, '\n'), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
