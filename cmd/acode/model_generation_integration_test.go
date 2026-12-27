//go:build unix

package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eddiectc/aharness/tools"
)

func modelGenerationToolCallResponse(path string) map[string]any {
	return map[string]any{
		"id": "chatcmpl-modelgen", "object": "chat.completion",
		"choices": []any{map[string]any{
			"index": 0,
			"message": map[string]any{
				"role": "assistant",
				"tool_calls": []any{map[string]any{
					"id": "call_generate_model", "type": "function",
					"function": map[string]any{
						"name":      "generate_model",
						"arguments": `{"intent":"mesh a crate","prompt":"a wooden crate","path":"` + path + `"}`,
					},
				}},
			},
			"finish_reason": "tool_calls",
		}},
		"usage": map[string]any{"prompt_tokens": 11, "completion_tokens": 7},
	}
}

// testGLBBytes returns a minimal structurally valid glTF 2.0 binary container:
// a single triangle mesh with one embedded buffer.
func testGLBBytes() []byte {
	bin := make([]byte, 36)
	for i, v := range []float32{0, 0, 0, 1, 0, 0, 0, 1, 0} {
		binary.LittleEndian.PutUint32(bin[i*4:], math.Float32bits(v))
	}
	doc := []byte(`{"asset":{"version":"2.0"},"scene":0,"scenes":[{"nodes":[0]}],"nodes":[{"mesh":0}],"meshes":[{"primitives":[{"attributes":{"POSITION":0}}]}],"buffers":[{"byteLength":36}],"bufferViews":[{"buffer":0,"byteOffset":0,"byteLength":36,"target":34962}],"accessors":[{"bufferView":0,"componentType":5126,"count":3,"type":"VEC3","min":[0,0,0],"max":[1,1,0]}]}`)
	for len(doc)%4 != 0 {
		doc = append(doc, ' ')
	}
	out := make([]byte, 0, 12+8+len(doc)+8+len(bin))
	out = binary.LittleEndian.AppendUint32(out, 0x46546C67) // "glTF"
	out = binary.LittleEndian.AppendUint32(out, 2)
	out = binary.LittleEndian.AppendUint32(out, uint32(12+8+len(doc)+8+len(bin)))
	out = binary.LittleEndian.AppendUint32(out, uint32(len(doc)))
	out = binary.LittleEndian.AppendUint32(out, 0x4E4F534A) // "JSON"
	out = append(out, doc...)
	out = binary.LittleEndian.AppendUint32(out, uint32(len(bin)))
	out = binary.LittleEndian.AppendUint32(out, 0x004E4942) // "BIN\x00"
	return append(out, bin...)
}

// fakeModelProvider serves one OpenAI-compatible 3D generation response with
// the fixture GLB and checks the request the SDK owns.
func fakeModelProvider(t *testing.T, wantModel, wantKey string) *httptest.Server {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"data": []any{map[string]any{"b64_glb": base64.StdEncoding.EncodeToString(testGLBBytes())}},
	})
	if err != nil {
		t.Fatalf("encode model response: %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/3d/generations" {
			t.Errorf("model provider request = %s %s, want POST /v1/3d/generations", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+wantKey {
			t.Errorf("model provider authorization = %q, want the configured key", got)
		}
		if got := r.Header.Get("User-Agent"); !strings.HasPrefix(got, "acode/") {
			t.Errorf("model provider user agent = %q, want the acode identity", got)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("model provider content type = %q, want application/json", got)
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		var request struct {
			Model          string `json:"model"`
			Prompt         string `json:"prompt"`
			ResponseFormat string `json:"response_format"`
		}
		if err := json.Unmarshal(body, &request); err != nil {
			t.Errorf("decode model provider request: %v", err)
		}
		if request.Model != wantModel || request.Prompt != "a wooden crate" || request.ResponseFormat != "b64_glb" {
			t.Errorf("model provider request = %+v, want model %q and b64_glb", request, wantModel)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	t.Cleanup(server.Close)
	return server
}

// TestBinaryGenerateModelSavesValidatedGLB exercises the toolset-v5 builtin end
// to end: the configured provider produces a validated GLB saved in the
// workspace, reported to the model, and recorded in the session log.
func TestBinaryGenerateModelSavesValidatedGLB(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	workspace := t.TempDir()
	const modelKey = "model-provider-secret"
	models := fakeModelProvider(t, "model-3d", modelKey)
	glb := testGLBBytes()

	var sawResult bool
	model := newFakeProvider(t, func(w http.ResponseWriter, _ *http.Request, call int, body []byte) {
		if call == 1 {
			names, err := requestToolNames(body)
			if err != nil {
				t.Errorf("decode request tools: %v", err)
				return
			}
			if !slices.Contains(names, "generate_model") {
				t.Errorf("first provider request does not declare generate_model:\n%s", body)
			}
			writeJSON(w, 200, modelGenerationToolCallResponse("crate.glb"))
			return
		}
		if !bytes.Contains(body, []byte("Generated 3D model crate.glb")) ||
			!bytes.Contains(body, []byte("static, unrigged mesh")) {
			t.Errorf("second provider request is missing the saved model result:\n%.4000s", body)
		}
		sawResult = true
		writeJSON(w, 200, chatFinalResponse("generated the crate model"))
	})
	run := runHarnessEnv(t, bin, workspace, filepath.Join(t.TempDir(), "state"), model.url,
		[]string{
			"ACODE_MODEL_GENERATION_URL=" + models.URL + "/v1/",
			"ACODE_MODEL_GENERATION_MODEL=model-3d",
			"ACODE_MODEL_GENERATION_KEY=" + modelKey,
		},
		"-task", "mesh a crate",
		"-model", "deepseek-v4.1-flash",
		"-max-turns", "5",
	)
	if run.exit != 0 {
		t.Fatalf("exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", run.exit, run.stdout, run.stderr)
	}
	if !sawResult {
		t.Fatal("the model never received the generated model")
	}
	if !strings.Contains(run.stdout, "generated the crate model") {
		t.Errorf("stdout = %q, want the final assistant text", run.stdout)
	}
	saved, err := os.ReadFile(filepath.Join(workspace, "crate.glb"))
	if err != nil {
		t.Fatalf("read generated model: %v", err)
	}
	if !bytes.Equal(saved, glb) {
		t.Fatalf("saved crate.glb = %d bytes, want the %d-byte validated GLB", len(saved), len(glb))
	}
	for _, want := range []string{
		`"type":"tool_result"`,
		`"name":"generate_model"`,
		`"code":"ok"`,
		`"toolset_version":"` + tools.Version + `"`,
	} {
		if !strings.Contains(run.log, want) {
			t.Errorf("session log missing %q:\n%s", want, run.log)
		}
	}
	for _, want := range []string{
		"model_generation_configured=true",
		"model_generation_host=127.0.0.1:",
		"model_generation_timeout_ms=300000",
	} {
		if !strings.Contains(run.stderr, want) {
			t.Errorf("startup log missing %q:\n%s", want, run.stderr)
		}
	}
	if strings.Contains(run.stderr, modelKey) {
		t.Errorf("startup log leaked the model provider key:\n%s", run.stderr)
	}
	if strings.Contains(run.log, modelKey) {
		t.Errorf("session log leaked the model provider key:\n%s", run.log)
	}
}

// TestBinaryGenerateModelUnavailable proves the tool is offered, dispatched,
// and recorded even with no provider configured: the recorded contract keeps a
// session resumable after the operator adds one.
func TestBinaryGenerateModelUnavailable(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	var sawResult bool
	model := newFakeProvider(t, func(w http.ResponseWriter, _ *http.Request, call int, body []byte) {
		if call == 1 {
			names, err := requestToolNames(body)
			if err != nil {
				t.Errorf("decode request tools: %v", err)
				return
			}
			if !slices.Contains(names, "generate_model") {
				t.Errorf("first provider request does not declare generate_model:\n%s", body)
			}
			writeJSON(w, 200, modelGenerationToolCallResponse("crate.glb"))
			return
		}
		if !bytes.Contains(body, []byte("[unavailable]")) ||
			!bytes.Contains(body, []byte("no 3D model provider is configured")) {
			t.Errorf("second provider request missing the unavailable result:\n%.4000s", body)
		}
		sawResult = true
		writeJSON(w, 200, chatFinalResponse("model generation is unavailable"))
	})
	run := runHarnessEnv(t, bin, t.TempDir(), filepath.Join(t.TempDir(), "state"), model.url, nil,
		"-task", "mesh a crate",
		"-model", "deepseek-v4.1-flash",
		"-max-turns", "5",
	)
	if run.exit != 0 {
		t.Fatalf("exit = %d\nstdout:\n%s\nstderr:\n%s", run.exit, run.stdout, run.stderr)
	}
	if !sawResult {
		t.Error("the model never saw the tool result")
	}
	if !strings.Contains(run.stdout, "model generation is unavailable") {
		t.Errorf("stdout = %q", run.stdout)
	}
	for _, want := range []string{
		`"name":"generate_model"`,
		`"code":"unavailable"`,
		`"toolset_version":"` + tools.Version + `"`,
	} {
		if !strings.Contains(run.log, want) {
			t.Errorf("session log missing %q:\n%s", want, run.log)
		}
	}
	if !strings.Contains(run.stderr, "model_generation_configured=false") {
		t.Errorf("startup log missing the model generation state:\n%s", run.stderr)
	}
}

// TestBinaryGenerateModelIncompleteConfigExitsTwo proves a partial provider is
// a startup config error before any session opens, not a per-call result.
func TestBinaryGenerateModelIncompleteConfigExitsTwo(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	stdout, stderr, exit := runHarnessRawEnv(t, bin, t.TempDir(), filepath.Join(t.TempDir(), "state"), "",
		[]string{"ACODE_MODEL_GENERATION_URL=https://models.example.test/v1"},
		nil,
		"-task", "mesh a crate",
		"-model", "deepseek-v4.1-flash",
	)
	if exit != 2 {
		t.Fatalf("exit = %d, want 2\nstdout:\n%s\nstderr:\n%s", exit, stdout, stderr)
	}
	if !strings.Contains(stderr, "model generation model is required") {
		t.Fatalf("stderr = %q, want the missing model", stderr)
	}
}

// TestBinaryGenerateModelInvalidGLBRecordsInvalidModel proves a provider that
// returns something other than a valid glTF 2.0 binary fails the call with the
// stable invalid_model code and leaves no file in the workspace.
func TestBinaryGenerateModelInvalidGLBRecordsInvalidModel(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	workspace := t.TempDir()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("keyless model provider authorization = %q, want none", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"b64_glb":"`+base64.StdEncoding.EncodeToString([]byte("plain text"))+`"}]}`)
	}))
	t.Cleanup(provider.Close)

	var sawResult bool
	model := newFakeProvider(t, func(w http.ResponseWriter, _ *http.Request, call int, body []byte) {
		if call == 1 {
			writeJSON(w, 200, modelGenerationToolCallResponse("crate.glb"))
			return
		}
		if !bytes.Contains(body, []byte("invalid GLB")) {
			t.Errorf("second provider request is missing the invalid GLB result:\n%.4000s", body)
		}
		sawResult = true
		writeJSON(w, 200, chatFinalResponse("the provider returned an invalid model"))
	})
	run := runHarnessEnv(t, bin, workspace, filepath.Join(t.TempDir(), "state"), model.url,
		[]string{
			"ACODE_MODEL_GENERATION_URL=" + provider.URL + "/v1",
			"ACODE_MODEL_GENERATION_MODEL=model-3d",
		},
		"-task", "mesh a crate",
		"-model", "deepseek-v4.1-flash",
		"-max-turns", "5",
	)
	if run.exit != 0 {
		t.Fatalf("exit = %d\nstdout:\n%s\nstderr:\n%s", run.exit, run.stdout, run.stderr)
	}
	if !sawResult {
		t.Error("the model never saw the invalid model result")
	}
	for _, want := range []string{`"name":"generate_model"`, `"code":"invalid_model"`} {
		if !strings.Contains(run.log, want) {
			t.Errorf("session log missing %q:\n%s", want, run.log)
		}
	}
	if _, err := os.Stat(filepath.Join(workspace, "crate.glb")); !os.IsNotExist(err) {
		t.Fatalf("invalid GLB left a workspace file: %v", err)
	}
}

// TestBinaryGenerateModelKeyRedactedFromProviderError proves the configured
// key never reaches the session log even when the provider echoes it in an
// error body: the SDK redacts it, and the host records no secret of its own, so
// the projected request the next model call receives is key-free.
func TestBinaryGenerateModelKeyRedactedFromProviderError(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	const modelKey = "model-provider-secret"
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"rejected key `+modelKey+`"}}`)
	}))
	t.Cleanup(provider.Close)

	model := newFakeProvider(t, func(w http.ResponseWriter, _ *http.Request, call int, body []byte) {
		if call == 1 {
			writeJSON(w, 200, modelGenerationToolCallResponse("crate.glb"))
			return
		}
		if !bytes.Contains(body, []byte("rejected the configured key")) {
			t.Errorf("second request is missing the provider error:\n%.4000s", body)
		}
		if bytes.Contains(body, []byte(modelKey)) {
			t.Errorf("projected request leaked the model provider key:\n%.4000s", body)
		}
		writeJSON(w, 200, chatFinalResponse("the provider refused the key"))
	})
	run := runHarnessEnv(t, bin, t.TempDir(), filepath.Join(t.TempDir(), "state"), model.url,
		[]string{
			"ACODE_MODEL_GENERATION_URL=" + provider.URL + "/v1",
			"ACODE_MODEL_GENERATION_MODEL=model-3d",
			"ACODE_MODEL_GENERATION_KEY=" + modelKey,
		},
		"-task", "mesh a crate",
		"-model", "deepseek-v4.1-flash",
		"-max-turns", "5",
	)
	if run.exit != 0 {
		t.Fatalf("exit = %d\nstdout:\n%s\nstderr:\n%s", run.exit, run.stdout, run.stderr)
	}
	for _, want := range []string{`"name":"generate_model"`, `"code":"http_error"`} {
		if !strings.Contains(run.log, want) {
			t.Errorf("session log missing %q:\n%s", want, run.log)
		}
	}
	if strings.Contains(run.log, modelKey) {
		t.Errorf("session log leaked the model provider key:\n%s", run.log)
	}
	if strings.Contains(run.stderr, modelKey) {
		t.Errorf("startup log leaked the model provider key:\n%s", run.stderr)
	}
}

// TestBinaryUIJSONRequestHidesModelProviderKey opens the shipped /request
// overlay after a generate_model provider error that echoes the bearer key:
// the transcript shows the redacted provider detail, the overlay renders the
// recorded exchange, and no protocol frame or log line carries the key.
func TestBinaryUIJSONRequestHidesModelProviderKey(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	const modelKey = "model-provider-secret"
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"rejected key `+modelKey+`"}}`)
	}))
	t.Cleanup(provider.Close)

	model := newFakeProvider(t, func(w http.ResponseWriter, _ *http.Request, call int, _ []byte) {
		if call == 1 {
			writeJSON(w, 200, modelGenerationToolCallResponse("crate.glb"))
			return
		}
		writeJSON(w, 200, chatFinalResponse("the provider refused the key"))
	})
	script := strings.Join([]string{
		`{"v":1,"type":"text","text":"mesh a crate"}`,
		`{"v":1,"type":"key","key":"enter"}`,
		`{"v":1,"type":"wait","until":"idle","timeout_ms":20000}`,
		`{"v":1,"type":"text","text":"/request"}`,
		`{"v":1,"type":"key","key":"enter"}`,
		`{"v":1,"type":"frame"}`,
		`{"v":1,"type":"quit"}`,
	}, "\n") + "\n"
	stdout, stderr, exit := runHarnessRawEnv(t, bin, t.TempDir(), t.TempDir(), model.url,
		[]string{
			"ACODE_MODEL_GENERATION_URL=" + provider.URL + "/v1",
			"ACODE_MODEL_GENERATION_MODEL=model-3d",
			"ACODE_MODEL_GENERATION_KEY=" + modelKey,
		},
		strings.NewReader(script),
		"-ui-json", "-ui-size", "500x30", "-model", "deepseek-v4.1-flash", "-log-requests",
	)
	if exit != 0 {
		t.Fatalf("exit = %d\nstdout:\n%s\nstderr:\n%s", exit, stdout, stderr)
	}
	out := collectUIJSON(t, stdout)
	request, ok := out.lastOverlay("request")
	if !ok {
		t.Fatalf("no request frame in:\n%s", stdout)
	}
	if !strings.Contains(request.text, "last model attempt") || !strings.Contains(request.text, `"model": "deepseek-v4.1-flash"`) {
		t.Errorf("/request does not show the recorded exchange:\n%s", request.text)
	}
	if !strings.Contains(stdout, "[redacted]") {
		t.Errorf("protocol output lacks the redacted provider detail:\n%s", stdout)
	}
	if strings.Contains(stdout, modelKey) {
		t.Errorf("/request protocol output leaked the model provider key:\n%s", stdout)
	}
	if strings.Contains(stderr, modelKey) {
		t.Errorf("startup log leaked the model provider key:\n%s", stderr)
	}
}
