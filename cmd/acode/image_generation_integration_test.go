//go:build unix

package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/eddiectc/aharness/tools"
)

func generateImageToolCallResponse(path string) map[string]any {
	return map[string]any{
		"id": "chatcmpl-imagegen", "object": "chat.completion",
		"choices": []any{map[string]any{
			"index": 0,
			"message": map[string]any{
				"role": "assistant",
				"tool_calls": []any{map[string]any{
					"id": "call_generate_image", "type": "function",
					"function": map[string]any{
						"name":      "generate_image",
						"arguments": `{"intent":"draw a logo","prompt":"a red square","path":"` + path + `"}`,
					},
				}},
			},
			"finish_reason": "tool_calls",
		}},
		"usage": map[string]any{"prompt_tokens": 11, "completion_tokens": 7},
	}
}

// fakeImageProvider serves one OpenAI-compatible images response carrying the
// fixture PNG and checks the request the SDK owns.
func fakeImageProvider(t *testing.T, wantModel, wantKey string) *httptest.Server {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"data": []any{map[string]any{"b64_json": base64.StdEncoding.EncodeToString(testPNGBytes(t))}},
	})
	if err != nil {
		t.Fatalf("encode image response: %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/images/generations" {
			t.Errorf("image provider path = %q, want /v1/images/generations", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+wantKey {
			t.Errorf("image provider authorization = %q, want the configured key", got)
		}
		if got := r.Header.Get("User-Agent"); !strings.HasPrefix(got, "acode/") {
			t.Errorf("image provider user agent = %q, want the acode identity", got)
		}
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		var request struct {
			Model          string `json:"model"`
			Prompt         string `json:"prompt"`
			ResponseFormat string `json:"response_format"`
		}
		if err := json.Unmarshal(body, &request); err != nil {
			t.Errorf("decode image provider request: %v", err)
		}
		if request.Model != wantModel || request.Prompt != "a red square" || request.ResponseFormat != "b64_json" {
			t.Errorf("image provider request = %+v, want model %q and b64_json", request, wantModel)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	t.Cleanup(server.Close)
	return server
}

// TestBinaryGenerateImageSavesAndReadsInSession exercises the toolset-v5
// builtin end to end: the configured provider produces an image that is saved
// in the workspace, reported to the model, and opened by read_image in the same
// session.
func TestBinaryGenerateImageSavesAndReadsInSession(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	workspace := t.TempDir()
	const imageKey = "image-provider-secret"
	images := fakeImageProvider(t, "image-model-1", imageKey)

	var readBack bool
	model := newFakeProvider(t, func(w http.ResponseWriter, _ *http.Request, call int, body []byte) {
		switch call {
		case 1:
			names, err := requestToolNames(body)
			if err != nil {
				t.Errorf("decode request tools: %v", err)
				return
			}
			if !slices.Contains(names, "generate_image") {
				t.Errorf("first provider request does not declare generate_image:\n%s", body)
			}
			writeJSON(w, 200, generateImageToolCallResponse("logo.png"))
		case 2:
			if !bytes.Contains(body, []byte("Generated 1 image(s)")) || !bytes.Contains(body, []byte("logo.png")) {
				t.Errorf("second provider request is missing the saved image result:\n%s", body)
			}
			writeJSON(w, 200, readImageToolCallResponse("verify the generated image", "logo.png"))
		default:
			if !bytes.Contains(body, []byte(`"image_url"`)) || !bytes.Contains(body, []byte(`"data:image/png;base64,`)) {
				t.Errorf("third provider request carries no generated image part:\n%s", body)
			}
			readBack = true
			writeJSON(w, 200, chatFinalResponse("generated and read the logo"))
		}
	})
	run := runHarnessEnv(t, bin, workspace, filepath.Join(t.TempDir(), "state"), model.url,
		[]string{
			"ACODE_IMAGE_GENERATION_URL=" + images.URL + "/v1/",
			"ACODE_IMAGE_GENERATION_MODEL=image-model-1",
			"ACODE_IMAGE_GENERATION_KEY=" + imageKey,
		},
		"-task", "draw a logo",
		"-model", "deepseek-v4.1-flash",
		"-max-turns", "6",
	)
	if run.exit != 0 {
		t.Fatalf("exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", run.exit, run.stdout, run.stderr)
	}
	if !readBack {
		t.Fatal("the model never received the generated image")
	}
	if !strings.Contains(run.stdout, "generated and read the logo") {
		t.Errorf("stdout = %q, want the final assistant text", run.stdout)
	}
	if info, err := os.Stat(filepath.Join(workspace, "logo.png")); err != nil || info.Size() == 0 {
		t.Fatalf("generated image in workspace: %v", err)
	}
	for _, want := range []string{
		`"type":"tool_result"`,
		`"name":"generate_image"`,
		`"name":"read_image"`,
		`"code":"ok"`,
		`"toolset_version":"` + tools.Version + `"`,
	} {
		if !strings.Contains(run.log, want) {
			t.Errorf("session log missing %q:\n%s", want, run.log)
		}
	}
	for _, want := range []string{
		"image_generation_configured=true",
		"image_generation_host=127.0.0.1:",
		"image_generation_timeout_ms=120000",
	} {
		if !strings.Contains(run.stderr, want) {
			t.Errorf("startup log missing %q:\n%s", want, run.stderr)
		}
	}
	if strings.Contains(run.stderr, imageKey) {
		t.Errorf("startup log leaked the image provider key:\n%s", run.stderr)
	}
	if strings.Contains(run.log, imageKey) {
		t.Errorf("session log leaked the image provider key:\n%s", run.log)
	}
}

// TestBinaryGenerateImageUnavailable proves the tool is offered, dispatched,
// and recorded even with no provider configured: the recorded contract is what
// keeps a session resumable after the operator adds one.
func TestBinaryGenerateImageUnavailable(t *testing.T) {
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
			if !slices.Contains(names, "generate_image") {
				t.Errorf("first provider request does not declare generate_image:\n%s", body)
			}
			writeJSON(w, 200, generateImageToolCallResponse("logo.png"))
			return
		}
		if !bytes.Contains(body, []byte("[unavailable]")) || !bytes.Contains(body, []byte("no image provider is configured")) {
			t.Errorf("second provider request missing the unavailable result:\n%.4000s", body)
		}
		sawResult = true
		writeJSON(w, 200, chatFinalResponse("image generation is unavailable"))
	})
	run := runHarnessEnv(t, bin, t.TempDir(), filepath.Join(t.TempDir(), "state"), model.url, nil,
		"-task", "draw a logo",
		"-model", "deepseek-v4.1-flash",
		"-max-turns", "5",
	)
	if run.exit != 0 {
		t.Fatalf("exit = %d\nstdout:\n%s\nstderr:\n%s", run.exit, run.stdout, run.stderr)
	}
	if !sawResult {
		t.Error("the model never saw the tool result")
	}
	if !strings.Contains(run.stdout, "image generation is unavailable") {
		t.Errorf("stdout = %q", run.stdout)
	}
	for _, want := range []string{
		`"name":"generate_image"`,
		`"code":"unavailable"`,
		`"toolset_version":"` + tools.Version + `"`,
	} {
		if !strings.Contains(run.log, want) {
			t.Errorf("session log missing %q:\n%s", want, run.log)
		}
	}
	if !strings.Contains(run.stderr, "image_generation_configured=false") {
		t.Errorf("startup log missing the image generation state:\n%s", run.stderr)
	}
}

// TestBinaryGenerateImageIncompleteConfigExitsTwo proves a partial provider is
// a startup config error before any session opens, not a per-call result.
func TestBinaryGenerateImageIncompleteConfigExitsTwo(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	stdout, stderr, exit := runHarnessRawEnv(t, bin, t.TempDir(), filepath.Join(t.TempDir(), "state"), "",
		[]string{"ACODE_IMAGE_GENERATION_URL=https://images.example.test/v1"},
		nil,
		"-task", "draw a logo",
		"-model", "deepseek-v4.1-flash",
	)
	if exit != 2 {
		t.Fatalf("exit = %d, want 2\nstdout:\n%s\nstderr:\n%s", exit, stdout, stderr)
	}
	if !strings.Contains(stderr, "image generation model is required") {
		t.Fatalf("stderr = %q, want the missing model", stderr)
	}
}

// TestBinaryGenerateImageKeyRedactedFromProviderError proves the configured key
// never reaches the session log even when the provider echoes it in an error
// body: the SDK redacts it, and the host records no secret of its own, so the
// projected request the next model call receives is key-free.
func TestBinaryGenerateImageKeyRedactedFromProviderError(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	const imageKey = "image-provider-secret"
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"rejected key `+imageKey+`"}}`)
	}))
	t.Cleanup(provider.Close)

	model := newFakeProvider(t, func(w http.ResponseWriter, _ *http.Request, call int, body []byte) {
		if call == 1 {
			writeJSON(w, 200, generateImageToolCallResponse("logo.png"))
			return
		}
		if !bytes.Contains(body, []byte("rejected the configured key")) {
			t.Errorf("second request is missing the provider error:\n%.4000s", body)
		}
		if bytes.Contains(body, []byte(imageKey)) {
			t.Errorf("projected request leaked the image provider key:\n%.4000s", body)
		}
		writeJSON(w, 200, chatFinalResponse("the provider refused the key"))
	})
	run := runHarnessEnv(t, bin, t.TempDir(), filepath.Join(t.TempDir(), "state"), model.url,
		[]string{
			"ACODE_IMAGE_GENERATION_URL=" + provider.URL + "/v1",
			"ACODE_IMAGE_GENERATION_MODEL=image-model-1",
			"ACODE_IMAGE_GENERATION_KEY=" + imageKey,
		},
		"-task", "draw a logo",
		"-model", "deepseek-v4.1-flash",
		"-max-turns", "5",
	)
	if run.exit != 0 {
		t.Fatalf("exit = %d\nstdout:\n%s\nstderr:\n%s", run.exit, run.stdout, run.stderr)
	}
	for _, want := range []string{`"name":"generate_image"`, `"code":"http_error"`} {
		if !strings.Contains(run.log, want) {
			t.Errorf("session log missing %q:\n%s", want, run.log)
		}
	}
	if strings.Contains(run.log, imageKey) {
		t.Errorf("session log leaked the image provider key:\n%s", run.log)
	}
	if strings.Contains(run.stderr, imageKey) {
		t.Errorf("startup log leaked the image provider key:\n%s", run.stderr)
	}
}

// TestBinaryUIJSONRequestHidesImageProviderKey opens the shipped /request
// overlay after a generate_image provider error that echoes the bearer key:
// the transcript shows the redacted provider detail, the overlay renders the
// recorded exchange, and no protocol frame or log line carries the key.
func TestBinaryUIJSONRequestHidesImageProviderKey(t *testing.T) {
	t.Parallel()
	bin := buildHarness(t)
	const imageKey = "image-provider-secret"
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"rejected key `+imageKey+`"}}`)
	}))
	t.Cleanup(provider.Close)

	model := newFakeProvider(t, func(w http.ResponseWriter, _ *http.Request, call int, _ []byte) {
		if call == 1 {
			writeJSON(w, 200, generateImageToolCallResponse("logo.png"))
			return
		}
		writeJSON(w, 200, chatFinalResponse("the provider refused the key"))
	})
	script := strings.Join([]string{
		`{"v":1,"type":"text","text":"draw a logo"}`,
		`{"v":1,"type":"key","key":"enter"}`,
		`{"v":1,"type":"wait","until":"idle","timeout_ms":20000}`,
		`{"v":1,"type":"text","text":"/request"}`,
		`{"v":1,"type":"key","key":"enter"}`,
		`{"v":1,"type":"frame"}`,
		`{"v":1,"type":"quit"}`,
	}, "\n") + "\n"
	stdout, stderr, exit := runHarnessRawEnv(t, bin, t.TempDir(), t.TempDir(), model.url,
		[]string{
			"ACODE_IMAGE_GENERATION_URL=" + provider.URL + "/v1",
			"ACODE_IMAGE_GENERATION_MODEL=image-model-1",
			"ACODE_IMAGE_GENERATION_KEY=" + imageKey,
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
	if strings.Contains(stdout, imageKey) {
		t.Errorf("/request protocol output leaked the image provider key:\n%s", stdout)
	}
	if strings.Contains(stderr, imageKey) {
		t.Errorf("startup log leaked the image provider key:\n%s", stderr)
	}
}
