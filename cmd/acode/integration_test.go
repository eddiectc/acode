//go:build unix

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type harnessRun struct {
	stdout string
	stderr string
	exit   int
	log    string
	id     string
}

func runHarness(t *testing.T, bin, workspace, stateDir, baseURL string, args ...string) harnessRun {
	t.Helper()
	return runHarnessEnv(t, bin, workspace, stateDir, baseURL, []string{"ACODE_PROVIDER_TOKEN=test-token"}, args...)
}

func runHarnessEnv(t *testing.T, bin, workspace, stateDir, baseURL string, extraEnv []string, args ...string) harnessRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = workspace
	env := testEnvBase()
	env = append(env, "ACODE_STATE_DIR="+stateDir)
	if baseURL != "" {
		env = append(env, "ACODE_PROVIDER_BASE_URL="+baseURL)
	}
	if !envHasKey(extraEnv, "ACODE_MODELS_DEV_URL") {
		env = append(env, testCatalogEnv())
	}
	env = append(env, extraEnv...)
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	exit := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("run harness: %v\nstderr:\n%s", err, stderr.String())
		}
		exit = ee.ExitCode()
	}
	return harnessRunResult(t, stateDir, stdout.String(), stderr.String(), exit)
}

// runHarnessInProcess records a session in-process with the same arguments and
// result as runHarnessEnv. Resume and fork tests use it for the seed run: the
// recorded session is their subject, and the seed's process boundary adds
// nothing. The run under test still executes the real binary, so signals, TTY
// handling, exit codes, and file modes stay real where they matter.
//
// The injected environment covers the CLI itself. Tool subprocesses still
// inherit the test process environment, so a seed must not inspect env vars
// through run_command.
func runHarnessInProcess(t *testing.T, workspace, stateDir, baseURL string, extraEnv []string, args ...string) harnessRun {
	t.Helper()
	if !hasFlag(args, "workspace") {
		args = append([]string{"-workspace", workspace}, args...)
	}
	env := integrationEnvWith(stateDir, baseURL, extraEnv)
	stdout, stderr, exit := runCLIEnv(t, envLookup(env), nil, args...)
	return harnessRunResult(t, stateDir, stdout, stderr, exit)
}

// runHarnessInProcessScript is runHarnessInProcess with a scripted stdin, for
// seed sessions whose process boundary is not under test.
func runHarnessInProcessScript(t *testing.T, workspace, stateDir, baseURL, script string, extraEnv []string, args ...string) harnessRun {
	t.Helper()
	if !hasFlag(args, "workspace") {
		args = append([]string{"-workspace", workspace}, args...)
	}
	env := integrationEnvWith(stateDir, baseURL, extraEnv)
	stdout, stderr, exit := runCLIEnv(t, envLookup(env), strings.NewReader(script), args...)
	return harnessRunResult(t, stateDir, stdout, stderr, exit)
}

func harnessRunResult(t *testing.T, stateDir, stdout, stderr string, exit int) harnessRun {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(stateDir, "sessions", "*.jsonl"))
	if err != nil || len(files) != 1 {
		t.Fatalf("session logs: %v, %v", files, err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimSuffix(filepath.Base(files[0]), ".jsonl")
	return harnessRun{stdout: stdout, stderr: stderr, exit: exit, log: string(data), id: id}
}

func hasFlag(args []string, name string) bool {
	for _, arg := range args {
		if arg == "-"+name || strings.HasPrefix(arg, "-"+name+"=") {
			return true
		}
	}
	return false
}

type fakeProvider struct {
	mu       sync.Mutex
	calls    int
	headers  []http.Header
	bodies   [][]byte
	url      string
	scenario func(w http.ResponseWriter, r *http.Request, call int, body []byte)
}

func newFakeProvider(t *testing.T, scenario func(w http.ResponseWriter, r *http.Request, call int, body []byte)) *fakeProvider {
	t.Helper()
	f := &fakeProvider{scenario: scenario}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 8<<20))
		f.mu.Lock()
		f.calls++
		call := f.calls
		f.headers = append(f.headers, r.Header.Clone())
		f.bodies = append(f.bodies, body)
		f.mu.Unlock()
		f.scenario(w, r, call, body)
	}))
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return f
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func chatToolCallResponse() map[string]any {
	return map[string]any{
		"id": "chatcmpl-1", "object": "chat.completion",
		"choices": []any{map[string]any{
			"index": 0,
			"message": map[string]any{
				"role":              "assistant",
				"reasoning_content": "check hello.txt before answering",
				"tool_calls": []any{map[string]any{
					"id": "call_1", "type": "function",
					"function": map[string]any{"name": "read_file", "arguments": `{"path":"hello.txt"}`},
				}},
			},
			"finish_reason": "tool_calls",
		}},
		"usage": map[string]any{"prompt_tokens": 11, "completion_tokens": 7},
	}
}

func chatFinalResponse(text string) map[string]any {
	return map[string]any{
		"id": "chatcmpl-2", "object": "chat.completion",
		"choices": []any{map[string]any{
			"index": 0, "message": map[string]any{"role": "assistant", "content": text}, "finish_reason": "stop",
		}},
		"usage": map[string]any{"prompt_tokens": 20, "completion_tokens": 4},
	}
}

// checkResponsesReasoningEcho verifies that the raw reasoning item returned
// with the first function call is replayed before that call, and that the
// stateless request asked for encrypted reasoning.
func checkResponsesReasoningEcho(t *testing.T, body []byte) {
	t.Helper()
	var request struct {
		Include []string `json:"include"`
		Input   []struct {
			Type             string `json:"type"`
			CallID           string `json:"call_id"`
			EncryptedContent string `json:"encrypted_content"`
		} `json:"input"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		t.Errorf("decode replayed responses request: %v", err)
		return
	}
	if len(request.Include) != 1 || request.Include[0] != "reasoning.encrypted_content" {
		t.Errorf("include = %#v, want reasoning.encrypted_content", request.Include)
	}
	reasoningIndex, callIndex := -1, -1
	for i, item := range request.Input {
		switch {
		case item.Type == "reasoning" && item.EncryptedContent == "responses-cipher" && reasoningIndex < 0:
			reasoningIndex = i
		case item.Type == "function_call" && item.CallID == "call_1":
			callIndex = i
		}
	}
	if reasoningIndex < 0 {
		t.Errorf("replayed request has no encrypted reasoning item: %s", body)
		return
	}
	if callIndex < 0 || reasoningIndex >= callIndex {
		t.Errorf("reasoning index %d must precede call_1 index %d: %s", reasoningIndex, callIndex, body)
	}
}

// checkChatReasoningEcho verifies that the runner and Chat adapter replayed the
// thinking that accompanied the first tool call, as DeepSeek-compatible
// endpoints require.
func checkChatReasoningEcho(t *testing.T, body []byte) {
	t.Helper()
	var request struct {
		Messages []struct {
			Role             string `json:"role"`
			ReasoningContent string `json:"reasoning_content"`
			ToolCalls        []struct {
				ID string `json:"id"`
			} `json:"tool_calls"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		t.Errorf("decode replayed request: %v", err)
		return
	}
	for _, message := range request.Messages {
		if message.Role != "assistant" {
			continue
		}
		if len(message.ToolCalls) == 1 && message.ToolCalls[0].ID == "call_1" {
			if got, want := message.ReasoningContent, "check hello.txt before answering"; got != want {
				t.Errorf("replayed reasoning_content = %q, want %q", got, want)
			}
			return
		}
	}
	t.Errorf("replayed request has no assistant message for call_1: %s", body)
}

func responsesToolCallResponse() map[string]any {
	return map[string]any{
		"id": "resp-1", "object": "response", "status": "completed",
		"output": []any{
			map[string]any{
				"type": "reasoning", "id": "rs_1", "summary": []any{},
				"encrypted_content": "responses-cipher",
			},
			map[string]any{
				"type": "function_call", "id": "fc_1", "call_id": "call_1", "name": "read_file",
				"arguments": `{"path":"hello.txt"}`,
			},
		},
		"usage": map[string]any{"input_tokens": 11, "output_tokens": 7},
	}
}

func responsesFinalResponse(text string) map[string]any {
	return map[string]any{
		"id": "resp-2", "object": "response", "status": "completed",
		"output": []any{map[string]any{
			"type": "message", "role": "assistant", "id": "msg_1",
			"content": []any{map[string]any{"type": "output_text", "text": text}},
		}},
		"usage": map[string]any{"input_tokens": 20, "output_tokens": 4},
	}
}

func TestBinaryRunsAllDialects(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	for _, tc := range []struct {
		model      string
		dialect    string
		context    int
		inputLimit int
		advertised int
		basePath   string
		path       string
		first      map[string]any
		final      map[string]any
	}{
		{
			model: "deepseek-v4.1-flash", dialect: "openai-chat", context: 1_000_000, inputLimit: 0, advertised: 384_000,
			basePath: testOpenAIRoutePath,
			path:     testOpenAIRoutePath + "/chat/completions", first: chatToolCallResponse(), final: chatFinalResponse("chat done"),
		},
		{
			model: "crouton-alpha-free", dialect: "openai-responses", context: 200_000, inputLimit: 0, advertised: 8_192,
			basePath: testOpenAIRoutePath,
			path:     testOpenAIRoutePath + "/responses", first: responsesToolCallResponse(), final: responsesFinalResponse("responses done"),
		},
		{
			model: "gemini-4-argon", dialect: "gemini", context: 1_048_576, inputLimit: 0, advertised: 65_536,
			basePath: testGeminiRoutePath,
			path:     testGeminiRoutePath + ":generateContent",
			first:    geminiToolCallResponse(), final: geminiFinalResponse("gemini done"),
		},
	} {
		t.Run(tc.model, func(t *testing.T) {
			t.Parallel()
			f := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request, call int, body []byte) {
				if r.URL.Path != tc.path {
					t.Errorf("path = %q, want %q", r.URL.Path, tc.path)
				}
				if call == 1 {
					writeJSON(w, 200, tc.first)
					return
				}
				if !bytes.Contains(body, []byte("hello from file")) {
					t.Errorf("second request missing tool result: %s", body)
				}
				switch tc.dialect {
				case "openai-chat":
					checkChatReasoningEcho(t, body)
				case "openai-responses":
					checkResponsesReasoningEcho(t, body)
				case "gemini":
					checkGeminiToolEcho(t, body)
				default:
					t.Errorf("unexpected dialect %q", tc.dialect)
				}
				writeJSON(w, 200, tc.final)
			})
			workspace := t.TempDir()
			if err := os.WriteFile(filepath.Join(workspace, "hello.txt"), []byte("hello from file\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			stateDir := filepath.Join(t.TempDir(), "state")
			baseURL := f.url + tc.basePath
			run := runHarness(t, bin, workspace, stateDir, f.url,
				"-batch",
				"-task", "read hello.txt and finish",
				"-model", tc.model,
				"-max-turns", "5",
			)
			if run.exit != 0 {
				t.Fatalf("exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", run.exit, run.stdout, run.stderr)
			}
			if !strings.Contains(run.stdout, "done") {
				t.Errorf("stdout = %q, want final assistant text", run.stdout)
			}
			for _, want := range []string{"session_start", "run_start", "model_response", "tool_result", "final", "run_end", "call_1", "hello from file"} {
				if !strings.Contains(run.log, want) {
					t.Errorf("log missing %q:\n%s", want, run.log)
				}
			}
			if _, err := os.Stat(filepath.Join(stateDir, "work", run.id)); !os.IsNotExist(err) {
				t.Errorf("work dir not removed: %v", err)
			}
			margin := tc.context / 20
			if margin < 1000 {
				margin = 1000
			}
			wantInput := tc.context - margin
			start, starts := recordedSession(t, filepath.Join(stateDir, "sessions", run.id+".jsonl"))
			if start.Provider != providerName || start.Model != tc.model || start.Dialect != tc.dialect {
				t.Errorf("session_start provider/model/dialect = %q/%q/%q", start.Provider, start.Model, start.Dialect)
			}
			if start.BaseURL != baseURL {
				t.Errorf("session_start base_url = %q, want the explicit loopback %q", start.BaseURL, baseURL)
			}
			if start.Limits.MaxContextTokens != tc.context || start.Limits.MaxOutputTokens != 0 {
				t.Errorf("session_start limits = %+v, want context %d and output 0", start.Limits, tc.context)
			}
			if len(starts) != 1 {
				t.Fatalf("run_start events = %d, want 1", len(starts))
			}
			rs := starts[0]
			if rs.Provider != providerName || rs.Model != tc.model || rs.Dialect != tc.dialect || rs.BaseURL != baseURL {
				t.Errorf("run_start = %+v", rs)
			}
			if rs.Limits.MaxContextTokens != tc.context || rs.Limits.MaxInputTokens != wantInput {
				t.Errorf("run_start limits = %+v, want context %d input %d", rs.Limits, tc.context, wantInput)
			}
			if rs.Limits.MaxOutputTokens != 0 {
				t.Errorf("run_start output = %d, want 0 (no harness cap)", rs.Limits.MaxOutputTokens)
			}
			// A fresh session starts from zero; the runner derives this from the
			// log, so the host must not pass its own value.
			if rs.ResumedFromSeq != 0 {
				t.Errorf("run_start resumed_from_seq = %d, want 0 for a fresh session", rs.ResumedFromSeq)
			}
			f.mu.Lock()
			bodies := append([][]byte(nil), f.bodies...)
			f.mu.Unlock()
			for i, body := range bodies {
				if hasJSONField(t, body, "max_tokens") || hasJSONField(t, body, "max_output_tokens") {
					t.Errorf("request %d includes an output budget without the flag: %s", i+1, body)
				}
			}
			for i, h := range f.headers {
				if got := h.Get("Authorization"); got != "Bearer test-token" {
					t.Errorf("request %d Authorization = %q", i+1, got)
				}
				if got := h.Get("x-opencode-session"); got != run.id {
					t.Errorf("request %d x-opencode-session = %q, want %q", i+1, got, run.id)
				}
				if got := h.Get("User-Agent"); !strings.HasPrefix(got, "acode/") {
					t.Errorf("request %d User-Agent = %q", i+1, got)
				}
			}
			info, err := os.Stat(filepath.Join(stateDir, "sessions", run.id+".jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != 0o600 {
				t.Errorf("session file mode = %o, want 600", got)
			}
			stateInfo, err := os.Stat(stateDir)
			if err != nil {
				t.Fatal(err)
			}
			if got := stateInfo.Mode().Perm(); got != 0o700 {
				t.Errorf("state dir mode = %o, want 700", got)
			}
		})
	}
}

func TestBinaryBaseURLPrefixRoutesModelPaths(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	const basePrefix = "/go-native"
	cases := []struct {
		name    string
		model   string
		path    string
		query   string
		answer  string
		stream  bool
		respond func(w http.ResponseWriter)
	}{
		{
			name:   "chat",
			model:  "deepseek-v4.1-flash",
			path:   basePrefix + testOpenAIRoutePath + "/chat/completions",
			answer: "chat done",
			respond: func(w http.ResponseWriter) {
				writeJSON(w, 200, chatFinalResponse("chat done"))
			},
		},
		{
			name:   "responses",
			model:  "crouton-alpha-free",
			path:   basePrefix + testOpenAIRoutePath + "/responses",
			answer: "responses done",
			respond: func(w http.ResponseWriter) {
				writeJSON(w, 200, responsesFinalResponse("responses done"))
			},
		},
		{
			name:   "gemini",
			model:  "gemini-4-argon",
			path:   basePrefix + testGeminiRoutePath + ":generateContent",
			answer: "gemini done",
			respond: func(w http.ResponseWriter) {
				writeJSON(w, 200, geminiFinalResponse("gemini done"))
			},
		},
		{
			name:   "gemini stream",
			model:  "gemini-4-argon",
			path:   basePrefix + testGeminiRoutePath + ":streamGenerateContent",
			query:  "alt=sse",
			answer: "gemini stream done",
			stream: true,
			respond: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				writeSSE(t, w, "", `{"candidates":[{"content":{"role":"model","parts":[{"text":"gemini stream done"}]},"finishReason":"STOP"}]}`)
				writeSSE(t, w, "", `{"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2}}`)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request, call int, body []byte) {
				if r.URL.Path != tc.path {
					t.Errorf("provider path = %q, want %q", r.URL.Path, tc.path)
				}
				if r.URL.RawQuery != tc.query {
					t.Errorf("provider query = %q, want %q", r.URL.RawQuery, tc.query)
				}
				tc.respond(w)
			})
			prefix := f.url + basePrefix
			workspace := t.TempDir()
			stateDir := filepath.Join(t.TempDir(), "state")
			args := []string{
				"-batch",
				"-task", "say done",
				"-model", tc.model,
				"-max-turns", "1",
			}
			if tc.stream {
				args = append(args, "-stream")
			}
			run := runHarnessEnv(t, bin, workspace, stateDir, prefix, []string{
				"ACODE_PROVIDER_TOKEN=test-token",
			}, args...)
			if run.exit != 0 {
				t.Fatalf("exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", run.exit, run.stdout, run.stderr)
			}
			if !strings.Contains(run.stdout, tc.answer) {
				t.Errorf("stdout = %q, want %q", run.stdout, tc.answer)
			}
			wantBase := prefix + strings.TrimSuffix(strings.TrimPrefix(tc.path, basePrefix), map[string]string{
				"chat":          "/chat/completions",
				"responses":     "/responses",
				"gemini":        ":generateContent",
				"gemini stream": ":streamGenerateContent",
			}[tc.name])
			start, _ := recordedSession(t, filepath.Join(stateDir, "sessions", run.id+".jsonl"))
			if start.BaseURL != wantBase {
				t.Errorf("session_start base_url = %q, want %q", start.BaseURL, wantBase)
			}
			f.mu.Lock()
			calls := f.calls
			f.mu.Unlock()
			if calls != 1 {
				t.Errorf("provider calls = %d, want 1", calls)
			}
		})
	}
}

func geminiToolCallResponse() map[string]any {
	return map[string]any{
		"candidates": []any{map[string]any{
			"content": map[string]any{"role": "model", "parts": []any{
				map[string]any{"text": "check hello.txt before answering", "thought": true, "thoughtSignature": "sig-thought"},
				map[string]any{
					"functionCall":     map[string]any{"id": "call_1", "name": "read_file", "args": map[string]any{"path": "hello.txt"}},
					"thoughtSignature": "sig-call",
				},
			}},
			"finishReason": "STOP",
		}},
		"usageMetadata": map[string]any{"promptTokenCount": 10, "candidatesTokenCount": 4},
	}
}

func geminiFinalResponse(text string) map[string]any {
	return map[string]any{
		"candidates": []any{map[string]any{
			"content":      map[string]any{"role": "model", "parts": []any{map[string]any{"text": text}}},
			"finishReason": "STOP",
		}},
		"usageMetadata": map[string]any{"promptTokenCount": 20, "candidatesTokenCount": 4},
	}
}

// checkGeminiToolEcho verifies the second Gemini request replays the native
// thought part and signature before the call, then answers it with a
// functionResponse carrying the workspace result, in that order.
func checkGeminiToolEcho(t *testing.T, body []byte) {
	t.Helper()
	var request struct {
		Contents []struct {
			Role  string `json:"role"`
			Parts []struct {
				Text             string `json:"text"`
				Thought          bool   `json:"thought"`
				ThoughtSignature string `json:"thoughtSignature"`
				FunctionCall     *struct {
					ID   string `json:"id"`
					Name string `json:"name"`
				} `json:"functionCall"`
				FunctionResponse *struct {
					ID       string `json:"id"`
					Name     string `json:"name"`
					Response struct {
						Name    string `json:"name"`
						Content string `json:"content"`
					} `json:"response"`
				} `json:"functionResponse"`
			} `json:"parts"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		t.Errorf("decode replayed gemini request: %v", err)
		return
	}
	thoughtIndex, callIndex, responseIndex := -1, -1, -1
	position := 0
	for _, content := range request.Contents {
		for _, part := range content.Parts {
			switch {
			case thoughtIndex < 0 && part.Thought && part.Text == "check hello.txt before answering" &&
				part.ThoughtSignature == "sig-thought":
				thoughtIndex = position
			case callIndex < 0 && part.FunctionCall != nil && part.FunctionCall.ID == "call_1" &&
				part.FunctionCall.Name == "read_file" && part.ThoughtSignature == "sig-call":
				callIndex = position
			case responseIndex < 0 && part.FunctionResponse != nil && part.FunctionResponse.ID == "call_1" &&
				part.FunctionResponse.Name == "read_file" &&
				part.FunctionResponse.Response.Name == "read_file" &&
				strings.Contains(part.FunctionResponse.Response.Content, "hello from file"):
				responseIndex = position
			}
			position++
		}
	}
	if thoughtIndex < 0 || callIndex < 0 || responseIndex < 0 ||
		thoughtIndex >= callIndex || callIndex >= responseIndex {
		t.Errorf("gemini replay thought/call/response positions = %d/%d/%d: %s",
			thoughtIndex, callIndex, responseIndex, body)
	}
}

func rawResponse(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func TestBinaryProviderFailures(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	tests := []struct {
		name      string
		scenario  func(w http.ResponseWriter, r *http.Request, call int, body []byte)
		wantExit  int
		wantCalls int
		wantLog   []string
	}{
		{
			name: "401 fast fail",
			scenario: func(w http.ResponseWriter, r *http.Request, call int, body []byte) {
				writeJSON(w, 401, map[string]any{"error": map[string]any{"message": "missing api key"}})
			},
			wantExit: 3, wantCalls: 1,
			wantLog: []string{"error", "provider_error"},
		},
		{
			name: "429 then success",
			scenario: func(w http.ResponseWriter, r *http.Request, call int, body []byte) {
				if call == 1 {
					w.Header().Set("Retry-After", "0")
					writeJSON(w, 429, map[string]any{"error": map[string]any{"message": "slow down"}})
					return
				}
				writeJSON(w, 200, chatFinalResponse("recovered"))
			},
			wantExit: 0, wantCalls: 2,
			wantLog: []string{"model_retry", "model_response", "completed"},
		},
		{
			name: "duplicate provider JSON",
			scenario: func(w http.ResponseWriter, r *http.Request, call int, body []byte) {
				rawResponse(w, 200, `{"choices":[],"choices":[]}`)
			},
			wantExit: 4, wantCalls: 1,
			wantLog: []string{"error", "protocol_error"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeProvider(t, tc.scenario)
			workspace := t.TempDir()
			stateDir := filepath.Join(t.TempDir(), "state")
			run := runHarness(t, bin, workspace, stateDir, f.url,
				"-task", "finish",
				"-model", "deepseek-v4.1-flash",
				"-max-turns", "2",
				"-max-output-tokens", "1000",
				"-max-context-tokens", "200000",
			)
			if run.exit != tc.wantExit {
				t.Fatalf("exit = %d, want %d\nstdout:\n%s\nstderr:\n%s", run.exit, tc.wantExit, run.stdout, run.stderr)
			}
			f.mu.Lock()
			calls := f.calls
			f.mu.Unlock()
			if calls != tc.wantCalls {
				t.Errorf("provider calls = %d, want %d", calls, tc.wantCalls)
			}
			for _, want := range tc.wantLog {
				if !strings.Contains(run.log, want) {
					t.Errorf("log missing %q:\n%s", want, run.log)
				}
			}
			if _, err := os.Stat(filepath.Join(stateDir, "work", run.id)); !os.IsNotExist(err) {
				t.Errorf("work dir not removed on error path: %v", err)
			}
			if strings.Contains(run.log, "test-token") {
				t.Errorf("provider token leaked into session log")
			}
		})
	}
}

func TestBinaryMissingTokenHint(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	f := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request, call int, body []byte) {
		writeJSON(w, 401, map[string]any{"error": map[string]any{"message": "Go requires a credential"}})
	})
	workspace := t.TempDir()
	stateDir := filepath.Join(t.TempDir(), "state")
	run := runHarnessEnv(t, bin, workspace, stateDir, f.url, nil,
		"-task", "finish",
		"-model", "deepseek-v4.1-flash",
		"-max-turns", "2",
		"-max-output-tokens", "1000",
		"-max-context-tokens", "200000",
	)
	if run.exit != 3 {
		t.Fatalf("exit = %d, want 3\nstdout:\n%s\nstderr:\n%s", run.exit, run.stdout, run.stderr)
	}
	if !strings.Contains(run.stderr, "ACODE_PROVIDER_TOKEN") {
		t.Errorf("stderr missing token hint:\n%s", run.stderr)
	}
	f.mu.Lock()
	headers := append([]http.Header(nil), f.headers...)
	f.mu.Unlock()
	if len(headers) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(headers))
	}
	if got := headers[0].Get("Authorization"); got != "" {
		t.Errorf("Authorization = %q, want omitted without a token", got)
	}
}

func TestSignalKillsChildAndCleansWorkDir(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	f := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request, call int, body []byte) {
		if call == 1 {
			writeJSON(w, 200, map[string]any{
				"id": "chatcmpl-sig", "object": "chat.completion",
				"choices": []any{map[string]any{
					"index": 0,
					"message": map[string]any{
						"role": "assistant",
						"tool_calls": []any{map[string]any{
							"id": "call_sig", "type": "function",
							"function": map[string]any{
								"name":      "run_command",
								"arguments": `{"command":"echo $$ > child.fifo; sleep 60","timeout_ms":60000}`,
							},
						}},
					},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5},
			})
			return
		}
		writeJSON(w, 200, chatFinalResponse("should not finish"))
	})
	workspace := t.TempDir()
	fifo := filepath.Join(workspace, "child.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(t.TempDir(), "state")
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin,
		"-task", "run a long command",
		"-model", "deepseek-v4.1-flash",
		"-max-turns", "3",
		"-max-output-tokens", "1000",
		"-max-context-tokens", "200000",
	)
	cmd.Dir = workspace
	cmd.Env = append(testEnvBase(),
		"ACODE_PROVIDER_BASE_URL="+f.url,
		"ACODE_PROVIDER_TOKEN=test-token",
		"ACODE_STATE_DIR="+stateDir,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reapOnCleanup(t, cmd)
	// The child writes its pid into a FIFO, so the test blocks until the
	// command is actually running without polling a file.
	fifoReader, err := os.OpenFile(fifo, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fifoReader.Close() }()
	if err := fifoReader.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(fifoReader).ReadString('\n')
	if err != nil {
		t.Fatalf("child pid was not written: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	var pid int
	if _, err := fmt.Sscanf(strings.TrimSpace(line), "%d", &pid); err != nil {
		t.Fatalf("parse child pid %q: %v", line, err)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	err = cmd.Wait()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 130 {
		t.Fatalf("wait = %v, want exit 130\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	// The process group must be gone, not merely detached. The parent reaps
	// its child before exiting, so the pid must already be gone.
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("child pid %d still alive: %v", pid, err)
	}
	files, err := filepath.Glob(filepath.Join(stateDir, "sessions", "*.jsonl"))
	if err != nil || len(files) != 1 {
		t.Fatalf("session logs: %v, %v", files, err)
	}
	logData, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	log := string(logData)
	for _, want := range []string{"interrupted", "final", "run_end", "tool_result", "canceled"} {
		if !strings.Contains(log, want) {
			t.Errorf("log missing %q:\n%s", want, log)
		}
	}
	id := strings.TrimSuffix(filepath.Base(files[0]), ".jsonl")
	if _, err := os.Stat(filepath.Join(stateDir, "work", id)); !os.IsNotExist(err) {
		t.Errorf("work dir not removed after signal: %v", err)
	}
}

func TestBinaryCompactsLargeToolHistory(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	const toolTurns = 20
	cmdJSON := `{"command":"head -c 2000 /dev/zero | tr '\\0' x","timeout_ms":30000}`
	f := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request, call int, body []byte) {
		if call <= toolTurns {
			writeJSON(w, 200, map[string]any{
				"id": fmt.Sprintf("chatcmpl-%d", call), "object": "chat.completion",
				"choices": []any{map[string]any{
					"index": 0,
					"message": map[string]any{
						"role": "assistant",
						"tool_calls": []any{map[string]any{
							"id": fmt.Sprintf("call_%d", call), "type": "function",
							"function": map[string]any{"name": "run_command", "arguments": cmdJSON},
						}},
					},
					"finish_reason": "tool_calls",
				}},
				"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5},
			})
			return
		}
		writeJSON(w, 200, chatFinalResponse("compacted and done"))
	})
	workspace := t.TempDir()
	stateDir := filepath.Join(t.TempDir(), "state")
	run := runHarness(t, bin, workspace, stateDir, f.url,
		"-task", "generate output",
		"-model", "deepseek-v4.1-flash",
		"-max-turns", "25",
		"-max-output-tokens", "1000",
		"-max-context-tokens", "12000",
	)
	if run.exit != 0 {
		t.Fatalf("exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", run.exit, run.stdout, run.stderr)
	}
	compacted := false
	for line := range strings.SplitSeq(strings.TrimSpace(run.log), "\n") {
		if line == "" {
			continue
		}
		var ev struct {
			Type string `json:"type"`
			Data struct {
				ElidedResults int `json:"elided_results"`
			} `json:"data"`
		}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("decode log line: %v\n%s", err, line)
		}
		if ev.Type == "compaction" && ev.Data.ElidedResults > 0 {
			compacted = true
		}
	}
	if !compacted {
		t.Errorf("log missing compaction event with elided results:\n%s", run.log)
	}
	if got := strings.Count(run.log, `"type":"tool_result"`); got != toolTurns {
		t.Errorf("tool results = %d, want %d", got, toolTurns)
	}
}

// generatedIDPattern matches the UUIDs the harness generates for sessions and
// runs, which necessarily differ between two equivalent runs.
var generatedIDPattern = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// nondeterministicEventFields are recorded values that differ between two
// equivalent runs: the built binary and the test binary stamp different build
// versions, and latencies vary. Neither is part of the resume contract.
var nondeterministicEventFields = []struct {
	pattern     *regexp.Regexp
	replacement string
}{
	{regexp.MustCompile(`"harness_version":"[^"]*"`), `"harness_version":"<version>"`},
	{regexp.MustCompile(`"(latency|first_token|delay|duration)_ms":[0-9]+`), `"${1}_ms":0`},
}

// TestInProcessCLIMatchesBinarySession guards the setup path used by resume and
// fork tests: the in-process CLI must record the same session contract as the
// built binary, or seeding a test in-process would silently change what the
// resumed run observes.
func TestInProcessCLIMatchesBinarySession(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	f := newFakeProvider(t, func(w http.ResponseWriter, r *http.Request, call int, body []byte) {
		writeJSON(w, 200, chatFinalResponse("done"))
	})
	args := []string{"-task", "first", "-model", "deepseek-v4.1-flash", "-max-output-tokens", "777"}

	// stream returns each event's type and payload with run-specific values
	// (paths, generated IDs, build version, timing) normalized.
	stream := func(run harnessRun, workspace, stateDir string) []string {
		t.Helper()
		events := readSessionEvents(t, sessionPathFor(stateDir, run.id))
		paths := strings.NewReplacer(workspace, "<workspace>", stateDir, "<state>")
		out := make([]string, 0, len(events))
		for _, ev := range events {
			data := generatedIDPattern.ReplaceAllString(paths.Replace(string(ev.Data)), "<id>")
			for _, field := range nondeterministicEventFields {
				data = field.pattern.ReplaceAllString(data, field.replacement)
			}
			out = append(out, string(ev.Type)+" "+data)
		}
		return out
	}

	builtWorkspace, builtState := t.TempDir(), filepath.Join(t.TempDir(), "state")
	built := runHarness(t, bin, builtWorkspace, builtState, f.url, args...)
	if built.exit != 0 {
		t.Fatalf("binary exit = %d\nstderr:\n%s", built.exit, built.stderr)
	}
	procWorkspace, procState := t.TempDir(), filepath.Join(t.TempDir(), "state")
	proc := runHarnessInProcess(t, procWorkspace, procState, f.url, nil, args...)
	if proc.exit != 0 {
		t.Fatalf("in-process exit = %d\nstderr:\n%s", proc.exit, proc.stderr)
	}

	want := stream(built, builtWorkspace, builtState)
	got := stream(proc, procWorkspace, procState)
	if len(got) != len(want) {
		t.Fatalf("in-process events = %d, want %d\nin-process:\n%s", len(got), len(want), strings.Join(got, "\n"))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("event %d mismatch\ngot:  %s\nwant: %s", i, got[i], want[i])
		}
	}
}
