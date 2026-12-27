//go:build unix

package main

import (
	"bytes"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func chatWebRenderToolCallResponse(rawURL string) map[string]any {
	return map[string]any{
		"id": "chatcmpl-render", "object": "chat.completion",
		"choices": []any{map[string]any{
			"index": 0,
			"message": map[string]any{
				"role": "assistant",
				"tool_calls": []any{map[string]any{
					"id": "call_render", "type": "function",
					"function": map[string]any{
						"name":      "web_render",
						"arguments": `{"intent":"measure the heading","url":"` + rawURL + `","selectors":["h1"],"styles":["font-size"]}`,
					},
				}},
			},
			"finish_reason": "tool_calls",
		}},
		"usage": map[string]any{"prompt_tokens": 11, "completion_tokens": 7},
	}
}

// TestBinaryWebRenderUnavailable proves the tool is offered, dispatched, and
// recorded even with no endpoint configured: the recorded contract is what
// makes a session created today resumable after the operator adds one.
func TestBinaryWebRenderUnavailable(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	var sawRenderCall bool
	model := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request, call int, body []byte) {
		if call == 1 {
			if !bytes.Contains(body, []byte(`"web_render"`)) {
				t.Errorf("first request did not offer web_render:\n%s", body)
			}
			writeJSON(w, 200, chatWebRenderToolCallResponse("http://127.0.0.1:8888/"))
			return
		}
		if !bytes.Contains(body, []byte("[unavailable]")) || !bytes.Contains(body, []byte("web_render is not configured")) {
			t.Errorf("second request missing the unavailable result:\n%s", body)
		}
		sawRenderCall = true
		writeJSON(w, 200, chatFinalResponse("rendering is unavailable"))
	})
	run := runHarnessEnv(t, bin, t.TempDir(), filepath.Join(t.TempDir(), "state"), model.url, nil,
		"-task", "measure the dashboard",
		"-model", "deepseek-v4.1-flash",
		"-max-turns", "5",
	)
	if run.exit != 0 {
		t.Fatalf("exit = %d\nstdout:\n%s\nstderr:\n%s", run.exit, run.stdout, run.stderr)
	}
	if !sawRenderCall {
		t.Error("the model never saw the tool result")
	}
	if !strings.Contains(run.stdout, "rendering is unavailable") {
		t.Errorf("stdout = %q", run.stdout)
	}
	for _, want := range []string{
		`"custom_tools"`,
		`"name":"web_render"`,
		`"concurrency_safe":false`,
		`"type":"tool_result"`,
		`"name":"web_render"`,
		`"code":"unavailable"`,
	} {
		if !strings.Contains(run.log, want) {
			t.Errorf("session log missing %q:\n%s", want, run.log)
		}
	}
	if !strings.Contains(run.stderr, "web_render_configured=false") {
		t.Errorf("startup log missing the render state:\n%s", run.stderr)
	}
}

// TestBinaryWebRenderResumeContract proves the recorded schema is
// authoritative: an unchanged session resumes, and an edited one is refused.
func TestBinaryWebRenderResumeContract(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	workspace := t.TempDir()
	stateDir := filepath.Join(t.TempDir(), "state")
	seed := newFakeProvider(t, func(w http.ResponseWriter, _ *http.Request, _ int, _ []byte) {
		writeJSON(w, 200, chatFinalResponse("seed done"))
	})
	run := runHarnessInProcess(t, workspace, stateDir, seed.url, nil,
		"-task", "seed the contract", "-model", "deepseek-v4.1-flash", "-max-turns", "5")
	if run.exit != 0 {
		t.Fatalf("seed exit = %d\nstderr:\n%s", run.exit, run.stderr)
	}
	path := filepath.Join(stateDir, "sessions", run.id+".jsonl")

	resume := newFakeProvider(t, func(w http.ResponseWriter, _ *http.Request, _ int, body []byte) {
		if !bytes.Contains(body, []byte(`"web_render"`)) {
			t.Errorf("resumed request did not offer the recorded tool:\n%s", body)
		}
		writeJSON(w, 200, chatFinalResponse("resumed"))
	})
	again := runHarnessEnv(t, bin, workspace, stateDir, resume.url, nil,
		"-resume", run.id, "-task", "continue", "-max-turns", "5")
	if again.exit != 0 {
		t.Fatalf("resume exit = %d\nstderr:\n%s", again.exit, again.stderr)
	}

	// Alter the recorded description; the engine must reject the resume rather
	// than silently record a new contract over the old session.
	editSessionStart(t, path, func(start map[string]any) {
		tools, _ := start["custom_tools"].([]any)
		if len(tools) != 1 {
			t.Fatalf("custom_tools = %#v, want one entry", start["custom_tools"])
		}
		tool, _ := tools[0].(map[string]any)
		tool["description"] = "Altered description."
	})
	mutated := newFakeProvider(t, func(w http.ResponseWriter, _ *http.Request, _ int, _ []byte) {
		writeJSON(w, 200, chatFinalResponse("must not run"))
	})
	failed := runHarnessEnv(t, bin, workspace, stateDir, mutated.url, nil,
		"-resume", run.id, "-task", "continue", "-max-turns", "5")
	if failed.exit == 0 {
		t.Fatalf("mutated resume succeeded\nstdout:\n%s", failed.stdout)
	}
	if !strings.Contains(failed.stderr, "tool set does not match the session") || !strings.Contains(failed.stderr, "description changed") {
		t.Fatalf("mutated resume error = %q", failed.stderr)
	}
}

// TestBinaryBatchDeniesRenderWithoutTheFlag proves the batch approval rule end
// to end: an origins list from the environment is not approval, and the model
// sees one actionable permission_denied instead of a tool that silently never
// runs.
func TestBinaryBatchDeniesRenderWithoutTheFlag(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `<html><head><title>Denied</title></head><body><h1>x</h1></body></html>`)
	}))
	t.Cleanup(page.Close)
	origin := strings.TrimSuffix(page.URL, "/")

	model := newFakeProvider(t, func(w http.ResponseWriter, _ *http.Request, call int, body []byte) {
		if call == 1 {
			writeJSON(w, 200, chatWebRenderToolCallResponse(page.URL+"/"))
			return
		}
		if !bytes.Contains(body, []byte("permission_denied")) || !bytes.Contains(body, []byte("-web-allowed-origins")) {
			t.Errorf("the denial was not actionable:\n%.4000s", body)
		}
		writeJSON(w, 200, chatFinalResponse("denied"))
	})
	run := runHarnessEnv(t, bin, t.TempDir(), filepath.Join(t.TempDir(), "state"), model.url,
		[]string{
			"ACODE_WEB_RENDER_URL=ws://127.0.0.1:9222",
			"ACODE_WEB_ALLOWED_ORIGINS=" + origin,
		},
		"-task", "measure the page",
		"-model", "deepseek-v4.1-flash",
		"-max-turns", "5",
	)
	if run.exit != 0 {
		t.Fatalf("exit = %d\nstdout:\n%s\nstderr:\n%s", run.exit, run.stdout, run.stderr)
	}
	if !strings.Contains(run.log, `"code":"permission_denied"`) {
		t.Errorf("session log missing the denial:\n%s", run.log)
	}
	if !strings.Contains(run.stderr, "web_render_approved=false") {
		t.Errorf("startup log does not report the missing approval:\n%s", run.stderr)
	}
}

// TestBinaryUIJSONDeniesRenderWithoutTheFlag proves the headless JSON driver is
// held to the same approval rule as batch: it runs without a terminal, its task
// can be seeded, and no protocol message approves a reach into a local origin,
// so an origins list from the environment is not an approval.
func TestBinaryUIJSONDeniesRenderWithoutTheFlag(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `<html><head><title>Denied</title></head><body><h1>x</h1></body></html>`)
	}))
	t.Cleanup(page.Close)
	origin := strings.TrimSuffix(page.URL, "/")

	model := newFakeProvider(t, func(w http.ResponseWriter, _ *http.Request, call int, body []byte) {
		if call == 1 {
			writeJSON(w, 200, chatWebRenderToolCallResponse(page.URL+"/"))
			return
		}
		if !bytes.Contains(body, []byte("permission_denied")) || !bytes.Contains(body, []byte("-web-allowed-origins")) {
			t.Errorf("the denial was not actionable:\n%.4000s", body)
		}
		writeJSON(w, 200, chatFinalResponse("denied"))
	})
	script := strings.Join([]string{
		`{"v":1,"type":"text","text":"measure the page"}`,
		`{"v":1,"type":"key","key":"enter"}`,
		`{"v":1,"type":"wait","until":"idle","timeout_ms":20000}`,
		`{"v":1,"type":"quit"}`,
	}, "\n") + "\n"
	_, stderr, exit := runHarnessRawEnv(t, bin, t.TempDir(), filepath.Join(t.TempDir(), "state"), model.url,
		[]string{
			"ACODE_WEB_RENDER_URL=ws://127.0.0.1:9222",
			"ACODE_WEB_ALLOWED_ORIGINS=" + origin,
		},
		strings.NewReader(script),
		"-ui-json", "-ui-size", "120x30",
		"-model", "deepseek-v4.1-flash",
		"-max-turns", "5",
	)
	if exit != 0 {
		t.Fatalf("exit = %d\nstderr:\n%s", exit, stderr)
	}
}

// TestBinaryForkKeepsTheRenderContract proves a fork records the tool and that
// its root grant can actually call it.
func TestBinaryForkKeepsTheRenderContract(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	workspace := t.TempDir()
	stateDir := filepath.Join(t.TempDir(), "state")
	seed := newFakeProvider(t, func(w http.ResponseWriter, _ *http.Request, _ int, _ []byte) {
		writeJSON(w, 200, chatFinalResponse("seed done"))
	})
	run := runHarnessInProcess(t, workspace, stateDir, seed.url, nil,
		"-task", "seed the contract", "-model", "deepseek-v4.1-flash", "-max-turns", "5")
	if run.exit != 0 {
		t.Fatalf("seed exit = %d\nstderr:\n%s", run.exit, run.stderr)
	}

	fork := newFakeProvider(t, func(w http.ResponseWriter, _ *http.Request, _ int, body []byte) {
		if !bytes.Contains(body, []byte(`"web_render"`)) {
			t.Errorf("the forked run did not offer the recorded tool:\n%.4000s", body)
		}
		writeJSON(w, 200, chatFinalResponse("forked"))
	})
	stdout, stderr, exit := runHarnessRawEnv(t, bin, workspace, stateDir, fork.url, nil, nil,
		"-batch", "-fork", run.id, "-task", "take it somewhere else", "-max-turns", "5")
	if exit != 0 {
		t.Fatalf("fork exit = %d\nstdout:\n%s\nstderr:\n%s", exit, stdout, stderr)
	}
	for _, path := range sessionFiles(t, stateDir) {
		if path == sessionPathFor(stateDir, run.id) {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		log := string(data)
		for _, want := range []string{`"name":"web_render"`, `"root_tools"`} {
			if !strings.Contains(log, want) {
				t.Errorf("fork log missing %q:\n%s", want, log)
			}
		}
		if !reachesRootGrant(t, log, "web_render") {
			t.Errorf("the forked root grant cannot call web_render:\n%s", log)
		}
		return
	}
	t.Fatal("the fork created no session")
}

// reachesRootGrant reports whether name appears in the recorded root_tools.
func reachesRootGrant(t *testing.T, log, name string) bool {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSuffix(log, "\n"), "\n") {
		var event struct {
			Type string `json:"type"`
			Data struct {
				RootTools []string `json:"root_tools"`
			} `json:"data"`
		}
		if err := jsonv2.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("decode session line: %v", err)
		}
		if event.Type != "session_start" {
			continue
		}
		for _, tool := range event.Data.RootTools {
			if tool == name {
				return true
			}
		}
	}
	return false
}

// TestBinaryResumeKeepsAPreRenderContract proves a session recorded before
// web_render existed still opens with exactly its recorded tools.
func TestBinaryResumeKeepsAPreRenderContract(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	workspace := t.TempDir()
	stateDir := filepath.Join(t.TempDir(), "state")
	seed := newFakeProvider(t, func(w http.ResponseWriter, _ *http.Request, _ int, _ []byte) {
		writeJSON(w, 200, chatFinalResponse("old session"))
	})
	run := runHarnessInProcess(t, workspace, stateDir, seed.url, nil,
		"-task", "seed an old session", "-model", "deepseek-v4.1-flash", "-max-turns", "5")
	if run.exit != 0 {
		t.Fatalf("seed exit = %d\nstderr:\n%s", run.exit, run.stderr)
	}
	path := filepath.Join(stateDir, "sessions", run.id+".jsonl")
	editSessionStart(t, path, func(start map[string]any) {
		delete(start, "custom_tools")
		root, _ := start["root_tools"].([]any)
		kept := make([]any, 0, len(root))
		for _, name := range root {
			if name != "web_render" {
				kept = append(kept, name)
			}
		}
		start["root_tools"] = kept
	})

	resume := newFakeProvider(t, func(w http.ResponseWriter, _ *http.Request, _ int, body []byte) {
		if bytes.Contains(body, []byte(`"web_render"`)) {
			t.Errorf("old session was widened with web_render:\n%s", body)
		}
		writeJSON(w, 200, chatFinalResponse("still the old contract"))
	})
	again := runHarnessEnv(t, bin, workspace, stateDir, resume.url, nil,
		"-resume", run.id, "-task", "continue", "-max-turns", "5")
	if again.exit != 0 {
		t.Fatalf("old-session resume exit = %d\nstderr:\n%s", again.exit, again.stderr)
	}
	if !strings.Contains(again.stdout, "still the old contract") {
		t.Errorf("stdout = %q", again.stdout)
	}
}

// TestBinaryWebRenderRealSidecar exercises the app path against a real CDP
// sidecar. It is skipped unless ACODE_RENDER_SMOKE_URL names one, because CI
// carries no browser.
func TestBinaryWebRenderRealSidecar(t *testing.T) {
	endpoint := os.Getenv("ACODE_RENDER_SMOKE_URL")
	if endpoint == "" {
		t.Skip("ACODE_RENDER_SMOKE_URL is not set; a running CDP sidecar is required")
	}
	bin := buildHarness(t)
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `<html><head><title>Dashboard</title></head><body><h1>Overview</h1><div class="card" style="padding:12px">one</div></body></html>`)
	}))
	t.Cleanup(page.Close)
	origin := strings.TrimSuffix(page.URL, "/")

	model := newFakeProvider(t, func(w http.ResponseWriter, _ *http.Request, call int, body []byte) {
		if call == 1 {
			writeJSON(w, 200, chatWebRenderToolCallResponse(page.URL+"/"))
			return
		}
		for _, want := range []string{`title: Dashboard`, `1 matches`, `font-size=32px`, `rect=`} {
			if !bytes.Contains(body, []byte(want)) {
				t.Errorf("second request missing %q:\n%s", want, body)
			}
		}
		writeJSON(w, 200, chatFinalResponse("measured"))
	})
	run := runHarnessEnv(t, bin, t.TempDir(), filepath.Join(t.TempDir(), "state"), model.url, nil,
		"-task", "measure the dashboard",
		"-model", "deepseek-v4.1-flash",
		"-max-turns", "5",
		"-web-render-url", endpoint,
		"-web-allowed-origins", origin,
	)
	if run.exit != 0 {
		t.Fatalf("exit = %d\nstdout:\n%s\nstderr:\n%s", run.exit, run.stdout, run.stderr)
	}
	for _, want := range []string{`"code":"ok"`, `"final_url":"` + page.URL + `/"`} {
		if !strings.Contains(run.log, want) {
			t.Errorf("session log missing %q:\n%s", want, run.log)
		}
	}
	if !strings.Contains(run.stderr, "web_render_configured=true") {
		t.Errorf("startup log missing the configured state:\n%s", run.stderr)
	}
}

// editSessionStart rewrites the session_start event in place.
func editSessionStart(t *testing.T, path string, mutate func(start map[string]any)) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read session: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	found := false
	for index, line := range lines {
		var event map[string]any
		if err := jsonv2.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("decode session line %d: %v", index, err)
		}
		if event["type"] != "session_start" {
			continue
		}
		start, ok := event["data"].(map[string]any)
		if !ok {
			t.Fatalf("session_start data is %T", event["data"])
		}
		mutate(start)
		encoded, err := jsonv2.Marshal(event)
		if err != nil {
			t.Fatalf("encode session_start: %v", err)
		}
		lines[index] = string(encoded)
		found = true
		break
	}
	if !found {
		t.Fatal("session_start event not found")
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatalf("write session: %v", err)
	}
}

func TestBinaryWebRenderRealSidecarScreenshot(t *testing.T) {
	endpoint := os.Getenv("ACODE_RENDER_SMOKE_URL")
	if endpoint == "" {
		t.Skip("ACODE_RENDER_SMOKE_URL is not set; a running CDP sidecar is required")
	}
	bin := buildHarness(t)
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `<html><head><title>Shot</title><style>body{background:#fff}</style></head><body><h1>Captured</h1></body></html>`)
	}))
	t.Cleanup(page.Close)
	origin := strings.TrimSuffix(page.URL, "/")

	model := newFakeProvider(t, func(w http.ResponseWriter, _ *http.Request, call int, body []byte) {
		if call == 1 {
			writeJSON(w, 200, map[string]any{
				"id": "chatcmpl-shot", "object": "chat.completion",
				"choices": []any{map[string]any{
					"index": 0,
					"message": map[string]any{
						"role": "assistant",
						"tool_calls": []any{map[string]any{
							"id": "call_shot", "type": "function",
							"function": map[string]any{
								"name":      "web_render",
								"arguments": `{"intent":"capture the page","url":"` + page.URL + `/?x=1","mode":"screenshot"}`,
							},
						}},
					},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]any{"prompt_tokens": 11, "completion_tokens": 7},
			})
			return
		}
		if !bytes.Contains(body, []byte("image/png")) {
			t.Errorf("the screenshot did not reach the model request:\n%.2000s", body)
		}
		writeJSON(w, 200, chatFinalResponse("captured"))
	})
	// The tool's target uses a query string, so the allowlist is the bare
	// origin while the page URL keeps its state.
	run := runHarnessEnv(t, bin, t.TempDir(), filepath.Join(t.TempDir(), "state"), model.url, nil,
		"-task", "capture the page",
		"-model", "deepseek-v4.1-flash",
		"-max-turns", "5",
		"-web-render-url", endpoint,
		"-web-allowed-origins", origin,
	)
	if run.exit != 0 {
		t.Fatalf("exit = %d\nstdout:\n%s\nstderr:\n%s", run.exit, run.stdout, run.stderr)
	}
	for _, want := range []string{
		`"media_type":"image/png"`,
		`"width":1440`,
		`"height":900`,
		`"mode":"screenshot"`,
	} {
		if !strings.Contains(run.log, want) {
			t.Errorf("session log missing %q:\n%s", want, run.log)
		}
	}
}
