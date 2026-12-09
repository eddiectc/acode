//go:build unix

package main

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func chatTodoToolCallResponse() map[string]any {
	return map[string]any{
		"id": "chatcmpl-todo", "object": "chat.completion",
		"choices": []any{map[string]any{
			"index": 0,
			"message": map[string]any{
				"role": "assistant",
				"tool_calls": []any{map[string]any{
					"id": "call_todo", "type": "function",
					"function": map[string]any{
						"name":      "todo",
						"arguments": `{"intent":"plan the work","items":[{"content":"write tests","status":"in_progress"},{"content":"run tests","status":"pending"}]}`,
					},
				}},
			},
			"finish_reason": "tool_calls",
		}},
		"usage": map[string]any{"prompt_tokens": 11, "completion_tokens": 7},
	}
}

func chatTodoReadResponse() map[string]any {
	return map[string]any{
		"id": "chatcmpl-todo-read", "object": "chat.completion",
		"choices": []any{map[string]any{
			"index": 0,
			"message": map[string]any{
				"role": "assistant",
				"tool_calls": []any{map[string]any{
					"id": "call_todo_read", "type": "function",
					"function": map[string]any{"name": "todo", "arguments": `{"intent":"read the plan"}`},
				}},
			},
			"finish_reason": "tool_calls",
		}},
		"usage": map[string]any{"prompt_tokens": 11, "completion_tokens": 7},
	}
}

func chatTodoCompleteResponse() map[string]any {
	return map[string]any{
		"id": "chatcmpl-todo-complete", "object": "chat.completion",
		"choices": []any{map[string]any{
			"index": 0,
			"message": map[string]any{
				"role": "assistant",
				"tool_calls": []any{map[string]any{
					"id": "call_todo_complete", "type": "function",
					"function": map[string]any{"name": "todo", "arguments": `{"intent":"mark the plan done","items":[{"content":"write tests","status":"completed"},{"content":"run tests","status":"completed"}]}`},
				}},
			},
			"finish_reason": "tool_calls",
		}},
		"usage": map[string]any{"prompt_tokens": 11, "completion_tokens": 7},
	}
}

func TestBinaryTodoRestoresOnResume(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	workspace := t.TempDir()
	stateDir := filepath.Join(t.TempDir(), "state")

	first := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request, call int, body []byte) {
		if call == 1 {
			writeJSON(w, 200, chatTodoToolCallResponse())
			return
		}
		writeJSON(w, 200, chatFinalResponse("planned"))
	})
	run := runHarnessInProcess(t, workspace, stateDir, first.url, nil,
		"-task", "plan the work", "-model", "deepseek-v4.1-flash", "-max-turns", "8")
	// The seed replies text-only with the checklist open, so the run
	// spends its three-hint streak and ends stuck (exit 4) with the list
	// recorded open for the resume to restore.
	if run.exit != 4 || run.id == "" {
		t.Fatalf("exit = %d id = %q, want 4 (stuck)\nstderr:\n%s", run.exit, run.id, run.stderr)
	}
	if !strings.Contains(run.log, `"kind":"unfinished_todo"`) {
		t.Fatalf("seed log missing the unfinished_todo limit:\n%s", run.log)
	}

	resumed := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request, call int, body []byte) {
		switch call {
		case 1:
			writeJSON(w, 200, chatTodoReadResponse())
		case 2:
			// The read runs in a new process with an empty registry; only the
			// recorded details can supply the list.
			for _, want := range []string{"[~] write tests", "[ ] run tests"} {
				if !bytes.Contains(body, []byte(want)) {
					t.Errorf("resumed read result missing %q:\n%s", want, body)
				}
			}
			writeJSON(w, 200, chatFinalResponse("resumed"))
		case 3:
			// The restored list is still open, so the SDK nudges instead
			// of accepting the stop; answer the hint by completing it.
			for _, want := range []string{"todo checklist still has 2 open items", "including the in_progress item", "write tests"} {
				if !bytes.Contains(body, []byte(want)) {
					t.Errorf("todo hint missing %q:\n%s", want, body)
				}
			}
			writeJSON(w, 200, chatTodoCompleteResponse())
		case 4:
			writeJSON(w, 200, chatFinalResponse("resumed"))
		default:
			t.Errorf("unexpected provider call %d", call)
			http.Error(w, "unexpected call", http.StatusInternalServerError)
		}
	})
	out := runHarness(t, bin, workspace, stateDir, resumed.url,
		"-resume", run.id, "-task", "continue", "-model", "deepseek-v4.1-flash", "-max-turns", "12")
	if out.exit != 0 {
		t.Fatalf("resume exit = %d\nstderr:\n%s", out.exit, out.stderr)
	}
	if !strings.Contains(out.stdout, "resumed") {
		t.Errorf("stdout = %q, want the resumed final text", out.stdout)
	}
	if !strings.Contains(out.log, `\n[~] write tests\n[ ] run tests\n`) {
		t.Errorf("session log does not record the restored checklist:\n%s", out.log)
	}
	// Four hints in all: the seed run spent its three-hint streak before
	// ending stuck, and the resumed run hints once before its completion
	// call. Without the nudge this is zero.
	if got := strings.Count(out.log, `"source":"todo-hint"`); got != 4 {
		t.Errorf("todo-hint events = %d, want 4:\n%s", got, out.log)
	}
}

func TestBinaryTodo(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	workspace := t.TempDir()
	provider := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request, call int, body []byte) {
		switch call {
		case 1:
			writeJSON(w, 200, chatTodoToolCallResponse())
		case 2:
			for _, want := range []string{"Todo list updated", "[~] write tests", "[ ] run tests"} {
				if !bytes.Contains(body, []byte(want)) {
					t.Errorf("second provider request missing %q:\n%s", want, body)
				}
			}
			writeJSON(w, 200, chatFinalResponse("todo done"))
		case 3:
			// The checklist is still open, so the SDK nudges instead of
			// accepting the stop; answer by completing the checklist.
			if !bytes.Contains(body, []byte("todo checklist still has 2 open items")) {
				t.Errorf("todo hint missing from the third request:\n%s", body)
			}
			writeJSON(w, 200, chatTodoCompleteResponse())
		case 4:
			writeJSON(w, 200, chatFinalResponse("todo done"))
		default:
			t.Errorf("unexpected provider call %d", call)
			http.Error(w, "unexpected call", http.StatusInternalServerError)
		}
	})

	run := runHarness(t, bin, workspace, filepath.Join(t.TempDir(), "state"), provider.url,
		"-task", "plan the work", "-model", "deepseek-v4.1-flash", "-max-turns", "5")
	if run.exit != 0 {
		t.Fatalf("exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", run.exit, run.stdout, run.stderr)
	}
	if !strings.Contains(run.stdout, "todo done") {
		t.Errorf("stdout = %q, want the final assistant text", run.stdout)
	}
	for _, want := range []string{
		`"type":"tool_result"`,
		`"name":"todo"`,
		`"code":"ok"`,
		`"output":"Todo list updated (2 items: 1 pending, 1 in progress, 0 completed)\n[~] write tests\n[ ] run tests\n"`,
	} {
		if !strings.Contains(run.log, want) {
			t.Errorf("session log missing %q:\n%s", want, run.log)
		}
	}
	if got := strings.Count(run.log, `"type":"tool_result"`); got != 2 {
		t.Errorf("tool_result events = %d, want 2", got)
	}
	if got := strings.Count(run.log, `"source":"todo-hint"`); got != 1 {
		t.Errorf("todo-hint events = %d, want 1", got)
	}
	entries, err := os.ReadDir(workspace)
	if err != nil {
		t.Fatalf("read workspace: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("todo wrote to the workspace: %v", entries)
	}
}

// A tool-call-free stop with an unfinished checklist continues with a
// recorded todo hint. Repeated tool-free stops escalate the hint, and the
// stop after the third records an unfinished_todo limit and ends stuck
// instead of completed.
func TestBinaryTodoHintContinuesTheRun(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	workspace := t.TempDir()
	provider := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request, call int, body []byte) {
		switch call {
		case 1:
			writeJSON(w, 200, chatTodoToolCallResponse())
		case 2:
			writeJSON(w, 200, chatFinalResponse("paused"))
		case 3:
			for _, want := range []string{
				"todo checklist still has 2 open items",
				"including the in_progress item", "write tests",
				"Continue with tool calls, mark completed items through `todo` before finishing text-only, or state that the task is blocked.",
			} {
				if !bytes.Contains(body, []byte(want)) {
					t.Errorf("todo hint missing %q:\n%s", want, body)
				}
			}
			writeJSON(w, 200, chatFinalResponse("again"))
		case 4, 5:
			for _, want := range []string{
				"Your last reply again made no tool call",
				"todo checklist still has 2 open items",
				"Repeated tool-call-free replies while items remain open end the run as stuck, not completed.",
			} {
				if !bytes.Contains(body, []byte(want)) {
					t.Errorf("escalated todo hint missing %q:\n%s", want, body)
				}
			}
			writeJSON(w, 200, chatFinalResponse("last try"))
		default:
			t.Errorf("unexpected provider call %d", call)
			http.Error(w, "unexpected call", http.StatusInternalServerError)
		}
	})
	run := runHarness(t, bin, workspace, filepath.Join(t.TempDir(), "state"), provider.url,
		"-task", "plan the work", "-model", "deepseek-v4.1-flash", "-max-turns", "8")
	if run.exit != 4 {
		t.Fatalf("exit = %d, want 4 (stuck)\nstdout:\n%s\nstderr:\n%s", run.exit, run.stdout, run.stderr)
	}
	if !strings.Contains(run.stdout, "last try") {
		t.Errorf("stdout = %q, want the text of the stop that ended stuck", run.stdout)
	}
	if got := strings.Count(run.log, `"source":"todo-hint"`); got != 3 {
		t.Errorf("todo-hint events = %d, want 3:\n%s", got, run.log)
	}
	if !strings.Contains(run.log, `"kind":"unfinished_todo"`) {
		t.Errorf("session log missing the unfinished_todo limit:\n%s", run.log)
	}
	if !strings.Contains(run.log, `"status":"stuck"`) {
		t.Errorf("run did not end stuck:\n%s", run.log)
	}
	if !strings.Contains(run.log, `"reason":"model stopped without tool calls with checklist unfinished"`) {
		t.Errorf("run did not end for the unfinished checklist:\n%s", run.log)
	}
	if strings.Contains(run.log, `"reason":"model completed the task"`) {
		t.Errorf("run ended completed with the checklist open:\n%s", run.log)
	}
}

// sseTodoToolCall streams one todo tool call with two checklist items.
func sseTodoToolCall(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	writeSSE(t, w, "", `{"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_todo","type":"function","function":{"name":"todo","arguments":""}}]}}]}`)
	writeSSE(t, w, "", `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"intent\":\"plan the work\",\"items\":[{\"content\":\"write tests\",\"status\":\"in_progress\"},{\"content\":\"run tests\",\"status\":\"pending\"}]}"}}]}}]}`)
	writeSSE(t, w, "", `{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`)
	writeSSE(t, w, "", `{"choices":[],"usage":{"prompt_tokens":11,"completion_tokens":7}}`)
	writeSSE(t, w, "", `[DONE]`)
}

// TestBinaryUIJSONTodoWidget proves a completed todo call updates the
// persistent widget in a frame, and that a resumed process restores the widget
// from the session log before any new tool call.
func TestBinaryUIJSONTodoWidget(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	workspace := t.TempDir()
	stateDir := t.TempDir()
	provider := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request, call int, body []byte) {
		switch call {
		case 1:
			sseTodoToolCall(t, w)
		case 2:
			sseFinal(t, w, "planned")
		case 3:
			for _, want := range []string{"todo checklist still has 2 open items", "including the in_progress item", "write tests"} {
				if !bytes.Contains(body, []byte(want)) {
					t.Errorf("todo hint missing %q:\n%s", want, body)
				}
			}
			sseFinal(t, w, "planned again")
		case 4, 5:
			for _, want := range []string{"Your last reply again made no tool call", "Repeated tool-call-free replies while items remain open end the run as stuck, not completed."} {
				if !bytes.Contains(body, []byte(want)) {
					t.Errorf("escalated todo hint missing %q:\n%s", want, body)
				}
			}
			if call == 4 {
				sseFinal(t, w, "still planned")
			} else {
				sseFinal(t, w, "giving up")
			}
		default:
			t.Errorf("unexpected provider call %d", call)
			http.Error(w, "unexpected call", http.StatusInternalServerError)
		}
	})
	script := strings.Join([]string{
		`{"v":1,"type":"text","text":"plan the work"}`,
		`{"v":1,"type":"key","key":"enter"}`,
		`{"v":1,"type":"wait","until":"idle","timeout_ms":20000}`,
		`{"v":1,"type":"frame"}`,
		`{"v":1,"type":"quit"}`,
	}, "\n") + "\n"
	stdout, stderr, exit := runHarnessRaw(t, bin, workspace, stateDir, provider.url, strings.NewReader(script),
		"-ui-json", "-ui-size", "80x24", "-model", "deepseek-v4.1-flash",
		"-max-output-tokens", "1000", "-max-context-tokens", "200000")
	if exit != 0 {
		t.Fatalf("exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", exit, stdout, stderr)
	}
	frame := lastFrameText(t, stdout)
	for _, want := range []string{"todo · 0/2 done", "[~] write tests", "[ ] run tests"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("frame lacks %q:\n%s", want, frame)
		}
	}
	files := sessionFiles(t, stateDir)
	if len(files) != 1 {
		t.Fatalf("session files = %v", files)
	}
	id := strings.TrimSuffix(filepath.Base(files[0]), ".jsonl")
	log, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(log), `"source":"todo-hint"`); got != 3 {
		t.Errorf("todo-hint events = %d, want 3:\n%s", got, log)
	}

	resumedScript := strings.Join([]string{
		`{"v":1,"type":"frame"}`,
		`{"v":1,"type":"quit"}`,
	}, "\n") + "\n"
	resumed, resumedErr, resumedExit := runHarnessRaw(t, bin, workspace, stateDir, provider.url,
		strings.NewReader(resumedScript), "-ui-json", "-resume", id, "-ui-size", "80x24")
	if resumedExit != 0 {
		t.Fatalf("resume exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", resumedExit, resumed, resumedErr)
	}
	if frame := lastFrameText(t, resumed); !strings.Contains(frame, "todo · 0/2 done") {
		t.Fatalf("resumed frame does not restore the widget:\n%s", frame)
	}
}
