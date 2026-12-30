//go:build unix

package main

import (
	jsonv2 "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/eddiectc/aharness/engine"
	"github.com/eddiectc/aharness/model"
	"github.com/eddiectc/aharness/tools"
)

// TestImageCapabilityFollowsTheResolvedModel pins read_image's gate input: a
// discovered model carries its catalog capability, while a resume or fork that
// inherits the recorded model leaves it unknown so the provider decides.
func TestImageCapabilityFollowsTheResolvedModel(t *testing.T) {
	t.Parallel()
	cfg := v1ResumeConfig(t)
	// A capability carried from the previous session must not survive a switch
	// to a session whose model is only replayed.
	carried := true
	cfg.ImageInput = &carried
	if err := applySessionDefaults(t.Context(), &cfg, v1State(), nil, nil); err != nil {
		t.Fatalf("applySessionDefaults: %v", err)
	}
	if cfg.ImageInput != nil {
		t.Fatalf("inherited model ImageInput = %v, want unknown", *cfg.ImageInput)
	}

	resolved := config{}
	entry := model.CatalogModel{
		ID:            "vision-model",
		Dialect:       model.DialectChat,
		BaseURL:       "https://example.invalid/v1",
		ContextWindow: 100_000,
		ImageInput:    true,
	}
	if err := applyCatalogModel(&resolved, entry, nil); err != nil {
		t.Fatalf("applyCatalogModel: %v", err)
	}
	if resolved.ImageInput == nil || !*resolved.ImageInput {
		t.Fatalf("resolved model ImageInput = %v, want the catalog capability", resolved.ImageInput)
	}
	if got := toolOptions(resolved, "", "").ImageInput; got == nil || !*got {
		t.Fatalf("toolOptions ImageInput = %v, want the resolved capability", got)
	}

	// The opened host's tool options are authoritative, so a TUI session switch
	// cannot leave cfg disagreeing with the gate read_image actually applies.
	opened := config{}
	applyResolvedSpec(&opened, engine.Spec{ToolOptions: tools.Options{ImageInput: boolPtr(false)}})
	if opened.ImageInput == nil || *opened.ImageInput {
		t.Fatalf("resolved spec ImageInput = %v, want the host's false", opened.ImageInput)
	}
	applyResolvedSpec(&opened, engine.Spec{})
	if opened.ImageInput != nil {
		t.Fatalf("resolved spec ImageInput = %v, want unknown", *opened.ImageInput)
	}
}

func TestNewCatalogSourceUsesOpenAIModelsEndpoint(t *testing.T) {
	t.Parallel()
	cfg := config{
		Provider:          providerUnorouter,
		ProviderModelsURL: "https://api.unorouter.com/v1/models",
		StateDir:          t.TempDir(),
		CatalogTimeout:    model.CatalogRequestTimeout,
		HarnessVersion:    "test",
		Token:             "secret",
	}
	source, err := newCatalogSource(cfg)
	if err != nil {
		t.Fatalf("newCatalogSource: %v", err)
	}
	if _, ok := source.(*model.OpenAIModelsSource); !ok {
		t.Fatalf("source type = %T, want *model.OpenAIModelsSource", source)
	}
}

func TestNewCatalogSourceDefaultsToModelsDev(t *testing.T) {
	t.Parallel()
	cfg := config{Provider: providerName, StateDir: t.TempDir(), CatalogTimeout: model.CatalogRequestTimeout, HarnessVersion: "test"}
	source, err := newCatalogSource(cfg)
	if err != nil {
		t.Fatalf("newCatalogSource: %v", err)
	}
	if _, ok := source.(*model.ModelsDevSource); !ok {
		t.Fatalf("source type = %T, want *model.ModelsDevSource", source)
	}
}

func TestProviderModelsFileSeedsDiscovery(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var auth string
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = r.Header.Get("Authorization")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"glm-test","object":"model"},{"id":"unknown","object":"model"}]}`))
	}))
	t.Cleanup(endpoint.Close)

	path := writeProviderModelsFile(t, providerModelsFile{
		Version:  1,
		Provider: providerUnorouter,
		Models: map[string]model.CatalogModel{
			"glm-test": {
				ID:               "glm-test",
				Name:             "GLM Test",
				Provider:         providerUnorouter,
				Dialect:          model.DialectChat,
				BaseURL:          "https://api.unorouter.com/v1",
				ContextWindow:    1_000_000,
				OutputLimit:      128_000,
				ToolCall:         true,
				ImageInput:       true,
				Reasoning:        true,
				ReasoningEfforts: []string{"high", "low"},
				Cost:             &model.CatalogCost{InputMicroUSD: 51_030, OutputMicroUSD: 160_382},
			},
		},
	})
	cfg := config{
		Provider:           providerUnorouter,
		ProviderModelsURL:  endpoint.URL + "/v1/models",
		ProviderModelsFile: path,
		StateDir:           t.TempDir(),
		CatalogTimeout:     model.CatalogRequestTimeout,
		HarnessVersion:     "test",
		Token:              "gateway-token",
	}
	source, err := newCatalogSource(cfg)
	if err != nil {
		t.Fatalf("newCatalogSource: %v", err)
	}
	cat, err := source.Revalidate(t.Context(), providerUnorouter)
	if err != nil {
		t.Fatalf("Revalidate: %v", err)
	}
	mu.Lock()
	gotAuth := auth
	mu.Unlock()
	if gotAuth != "Bearer gateway-token" {
		t.Fatalf("Authorization = %q, want bearer token", gotAuth)
	}
	seeded, err := cat.Lookup("glm-test")
	if err != nil {
		t.Fatalf("Lookup(glm-test): %v", err)
	}
	if err := seeded.Validate(); err != nil {
		t.Fatalf("seeded model is not usable: %v", err)
	}
	if seeded.ContextWindow != 1_000_000 || seeded.OutputLimit != 128_000 || !seeded.ToolCall || !seeded.ImageInput || !seeded.Reasoning {
		t.Fatalf("seeded metadata = %+v", seeded)
	}
	if seeded.BaseURL != "https://api.unorouter.com/v1" || seeded.Dialect != model.DialectChat {
		t.Fatalf("seeded route = %q %q", seeded.Dialect, seeded.BaseURL)
	}
	if seeded.Cost == nil || seeded.Cost.InputMicroUSD != 51_030 || seeded.Cost.OutputMicroUSD != 160_382 {
		t.Fatalf("seeded cost = %+v", seeded.Cost)
	}
	if got := strings.Join(seeded.ReasoningEfforts, ","); got != "low,high" {
		t.Fatalf("seeded efforts = %q, want SDK-normalized low,high", got)
	}
	unknown, err := cat.Lookup("unknown")
	if err != nil {
		t.Fatalf("Lookup(unknown): %v", err)
	}
	if unknown.Usable() {
		t.Fatalf("unseeded model is usable: %+v", unknown)
	}
	if !strings.Contains(unknown.Unavailable, "missing dialect") {
		t.Fatalf("unseeded unavailable reason = %q", unknown.Unavailable)
	}
}

func TestLoadProviderModelsFileRejectsInvalid(t *testing.T) {
	t.Parallel()
	validEntry := model.CatalogModel{
		ID:            "m",
		Dialect:       model.DialectChat,
		BaseURL:       "https://api.unorouter.com/v1",
		ContextWindow: 1000,
		ToolCall:      true,
	}
	write := func(t *testing.T, body string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "models.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("write fixture: %v", err)
		}
		return path
	}
	marshal := func(t *testing.T, doc providerModelsFile) string {
		t.Helper()
		data, err := jsonv2.Marshal(doc)
		if err != nil {
			t.Fatalf("marshal fixture: %v", err)
		}
		return string(data)
	}
	cases := []struct {
		name string
		path func(t *testing.T) string
	}{
		{name: "missing", path: func(t *testing.T) string { return filepath.Join(t.TempDir(), "missing.json") }},
		{name: "malformed json", path: func(t *testing.T) string { return write(t, "{") }},
		{name: "unknown member", path: func(t *testing.T) string {
			return write(t, `{"version":1,"provider":"unorouter","models":{"m":{"id":"m","context_window":1,"toolcall":true}}}`)
		}},
		{name: "wrong version", path: func(t *testing.T) string {
			return write(t, marshal(t, providerModelsFile{Version: 2, Provider: providerUnorouter, Models: map[string]model.CatalogModel{"m": validEntry}}))
		}},
		{name: "wrong provider", path: func(t *testing.T) string {
			return write(t, marshal(t, providerModelsFile{Version: 1, Provider: providerName, Models: map[string]model.CatalogModel{"m": validEntry}}))
		}},
		{name: "no models", path: func(t *testing.T) string {
			return write(t, marshal(t, providerModelsFile{Version: 1, Provider: providerUnorouter, Models: map[string]model.CatalogModel{}}))
		}},
		{name: "id mismatch", path: func(t *testing.T) string {
			return write(t, marshal(t, providerModelsFile{Version: 1, Provider: providerUnorouter, Models: map[string]model.CatalogModel{"m": {
				ID: "other", Dialect: model.DialectChat, BaseURL: "https://api.unorouter.com/v1", ContextWindow: 1000, ToolCall: true,
			}}}))
		}},
		{name: "entry provider mismatch", path: func(t *testing.T) string {
			entry := validEntry
			entry.Provider = providerName
			return write(t, marshal(t, providerModelsFile{Version: 1, Provider: providerUnorouter, Models: map[string]model.CatalogModel{"m": entry}}))
		}},
		{name: "unsupported dialect", path: func(t *testing.T) string {
			return write(t, `{"version":1,"provider":"unorouter","models":{"m":{"id":"m","dialect":"openai","base_url":"https://api.unorouter.com/v1","context_window":1000,"tool_call":true}}}`)
		}},
		{name: "missing base url", path: func(t *testing.T) string {
			return write(t, `{"version":1,"provider":"unorouter","models":{"m":{"id":"m","dialect":"openai-chat","context_window":1000,"tool_call":true}}}`)
		}},
		{name: "missing context", path: func(t *testing.T) string {
			return write(t, `{"version":1,"provider":"unorouter","models":{"m":{"id":"m","dialect":"openai-chat","base_url":"https://api.unorouter.com/v1","tool_call":true}}}`)
		}},
		{name: "tool calls disabled", path: func(t *testing.T) string {
			entry := validEntry
			entry.ToolCall = false
			return write(t, marshal(t, providerModelsFile{Version: 1, Provider: providerUnorouter, Models: map[string]model.CatalogModel{"m": entry}}))
		}},
		{name: "oversized", path: func(t *testing.T) string {
			return write(t, strings.Repeat(" ", maxProviderModelsFileBytes+1))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := tc.path(t)
			if _, err := loadProviderModelsFile(path, providerUnorouter); err == nil {
				t.Fatalf("loadProviderModelsFile(%s) succeeded, want an error", path)
			}
		})
	}
}

// writeProviderModelsFile marshals a seed document to a temporary file.
func writeProviderModelsFile(t *testing.T, doc providerModelsFile) string {
	t.Helper()
	data, err := jsonv2.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal provider models file: %v", err)
	}
	path := filepath.Join(t.TempDir(), "unorouter-models.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write provider models file: %v", err)
	}
	return path
}
