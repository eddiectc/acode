package main

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eddiectc/aharness/model"
)

const testModelsDevFixture = `{
  "unorouter": {
    "npm": "@ai-sdk/openai-compatible",
    "api": "https://api.unorouter.com/v1",
    "models": {
      "dev-fallback": {
        "name": "Dev Fallback",
        "tool_call": true,
        "attachment": true,
        "reasoning": true,
        "reasoning_options": [
          {"type": "effort", "values": ["high", "low", "high"]},
          {"type": "toggle"}
        ],
        "limit": {"context": 300000, "output": 50000},
        "modalities": {"input": ["text", "image"], "output": ["text"]},
        "cost": {"input": 0, "output": 0},
        "unknown_field": "ignored"
      }
    }
  }
}`

const testPricingFixture = `{
  "models": [
    {"model_name":"glm-5.3:free","type":"text","chat":true,"tags":["Text","Tools","Reasoning"],"supported_endpoint_types":["openai"],"input_price":0.5,"output_price":1.25},
    {"model_name":"vision-model","type":"text","chat":true,"tags":["Text","Tools","Vision","Reasoning"],"supported_endpoint_types":["openai"],"input_price":0.15,"output_price":0.6},
    {"model_name":"dev-fallback","type":"text","chat":true,"tags":[],"supported_endpoint_types":["openai"]},
    {"model_name":"missing-tools","type":"text","chat":true,"tags":["Text"],"supported_endpoint_types":["openai"]},
    {"model_name":"not-chat","type":"embedding","chat":false,"tags":["Embedding"],"supported_endpoint_types":["openai"]},
    {"model_name":"endpoint-other","type":"text","chat":true,"tags":["Text","Tools"],"supported_endpoint_types":["anthropic"]},
    {"model_name":"disabled","type":"text","chat":true,"tags":["Text","Tools"],"supported_endpoint_types":["openai"]},
    {"model_name":"missing-context","type":"text","chat":true,"tags":["Text","Tools"],"supported_endpoint_types":["openai"]}
  ]
}`

const testModelsFixture = `{
  "object": "list",
  "data": [
    {"id":"glm-5.3:free","object":"model","context_length":1000000,"max_output_tokens":128000,"supported_endpoint_types":["openai"]},
    {"id":"vision-model","object":"model","context_length":200000,"max_output_tokens":320000,"supported_endpoint_types":["openai"]},
    {"id":"dev-fallback","object":"model","supported_endpoint_types":["openai"]},
    {"id":"missing-tools","object":"model","context_length":100000,"max_output_tokens":8000,"supported_endpoint_types":["openai"]},
    {"id":"not-chat","object":"model","context_length":1000,"supported_endpoint_types":["openai"]},
    {"id":"endpoint-other","object":"model","context_length":1000,"max_output_tokens":100,"supported_endpoint_types":["anthropic"]},
    {"id":"missing-price","object":"model","context_length":50000,"supported_endpoint_types":["openai"]},
    {"id":"override-included","object":"model","supported_endpoint_types":["openai"]},
    {"id":"disabled","object":"model","context_length":1000,"max_output_tokens":100,"supported_endpoint_types":["openai"]},
    {"id":"missing-context","object":"model","supported_endpoint_types":["openai"]}
  ]
}`

type seedDocument struct {
	Version  int                           `json:"version"`
	Provider string                        `json:"provider"`
	Models   map[string]model.CatalogModel `json:"models"`
}

func TestRefreshMergesAndFiltersModels(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var auth string
	modelsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		auth = r.Header.Get("Authorization")
		mu.Unlock()
		writeTestJSON(w, http.StatusOK, testModelsFixture)
	}))
	t.Cleanup(modelsSrv.Close)
	catalogSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("pricing catalog Authorization = %q, want empty", got)
		}
		writeTestJSON(w, http.StatusOK, testPricingFixture)
	}))
	t.Cleanup(catalogSrv.Close)
	modelsDevSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("models.dev Authorization = %q, want empty", got)
		}
		writeTestJSON(w, http.StatusOK, testModelsDevFixture)
	}))
	t.Cleanup(modelsDevSrv.Close)

	dir := t.TempDir()
	overridesPath := filepath.Join(dir, "unorouter-overrides.json")
	writeTestFile(t, overridesPath, `{
  "models": {
    "override-included": {
      "enabled": true,
      "name": "Override Model",
      "context_window": 1000000,
      "max_output_tokens": 64000,
      "tool_call": true,
      "image_input": true,
      "reasoning": true,
      "reasoning_efforts": ["low", "high"]
    },
    "disabled": {"enabled": false}
  }
}`)
	configPath := filepath.Join(dir, "config.yaml")
	writeTestFile(t, configPath, "# header\n\ngeneral_settings:\n  master_key: os.environ/LITELLM_MASTER_KEY\n\n"+beginMarker+"\n"+endMarker+"\n\n# trailing comment\n")
	seedPath := filepath.Join(dir, "unorouter-models.json")

	opts := options{
		modelsURL:         modelsSrv.URL + "/v1/models",
		catalogURL:        catalogSrv.URL + "/api/pricing/catalog",
		modelsDevURL:      modelsDevSrv.URL + "/api.json",
		overridesPath:     overridesPath,
		litellmConfigPath: configPath,
		acodeModelsPath:   seedPath,
		baseURL:           defaultBaseURL,
		token:             "secret-token",
		timeout:           5 * time.Second,
	}
	summary, err := refresh(t.Context(), opts)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	mu.Lock()
	gotAuth := auth
	mu.Unlock()
	if gotAuth != "Bearer secret-token" {
		t.Fatalf("Authorization = %q, want bearer token", gotAuth)
	}
	if summary.included != 4 {
		t.Fatalf("included = %d, want 4", summary.included)
	}
	wantSkipped := map[string]int{
		"disabled by override":             1,
		"missing context window":           1,
		"not a chat text model":            1,
		"not in unorouter pricing catalog": 1,
		"not OpenAI-compatible":            1,
		"tool calls not advertised":        1,
	}
	if len(summary.skipped) != len(wantSkipped) {
		t.Fatalf("skipped = %v, want %v", summary.skipped, wantSkipped)
	}
	for reason, want := range wantSkipped {
		if got := summary.skipped[reason]; got != want {
			t.Errorf("skipped[%q] = %d, want %d", reason, got, want)
		}
	}

	seedData, err := os.ReadFile(seedPath)
	if err != nil {
		t.Fatalf("read seed: %v", err)
	}
	var seed seedDocument
	if err := jsonv2.Unmarshal(seedData, &seed, jsonv2.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("seed does not match the acode seed schema: %v\n%s", err, seedData)
	}
	if seed.Version != 1 || seed.Provider != "unorouter" || len(seed.Models) != 4 {
		t.Fatalf("seed header = version %d provider %q models %d", seed.Version, seed.Provider, len(seed.Models))
	}
	if _, ok := seed.Models["missing-tools"]; ok {
		t.Fatal("seed contains skipped missing-tools")
	}
	glm := seed.Models["glm-5.3:free"]
	if glm.ID != "glm-5.3:free" || glm.Name != "glm-5.3:free" || glm.Dialect != model.DialectChat || glm.BaseURL != defaultBaseURL {
		t.Fatalf("glm entry = %+v", glm)
	}
	if glm.ContextWindow != 1_000_000 || glm.OutputLimit != 128_000 || !glm.ToolCall || !glm.Reasoning || glm.ImageInput {
		t.Fatalf("glm metadata = %+v", glm)
	}
	if glm.Cost == nil || glm.Cost.InputMicroUSD != 500_000 || glm.Cost.OutputMicroUSD != 1_250_000 {
		t.Fatalf("glm cost = %+v", glm.Cost)
	}
	vision := seed.Models["vision-model"]
	if !vision.ImageInput || !vision.Reasoning || vision.ContextWindow != 200_000 || vision.OutputLimit != 200_000 {
		t.Fatalf("vision metadata = %+v", vision)
	}
	dev := seed.Models["dev-fallback"]
	if dev.Name != "Dev Fallback" || dev.ContextWindow != 300_000 || dev.OutputLimit != 50_000 || !dev.ToolCall || !dev.ImageInput || !dev.Reasoning {
		t.Fatalf("dev fallback metadata = %+v", dev)
	}
	if got := strings.Join(dev.ReasoningEfforts, ","); got != "low,high" {
		t.Fatalf("dev fallback efforts = %q, want low,high", got)
	}
	override := seed.Models["override-included"]
	if override.Name != "Override Model" || override.ContextWindow != 1_000_000 || override.OutputLimit != 64_000 || !override.ToolCall || !override.ImageInput || !override.Reasoning || override.Cost != nil {
		t.Fatalf("override metadata = %+v", override)
	}
	if got := strings.Join(override.ReasoningEfforts, ","); got != "low,high" {
		t.Fatalf("override efforts = %q, want low,high", got)
	}

	configData, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	configText := string(configData)
	if !strings.Contains(configText, "# header") || !strings.Contains(configText, "# trailing comment") || !strings.Contains(configText, "master_key: os.environ/LITELLM_MASTER_KEY") {
		t.Fatalf("config static content was not preserved:\n%s", configText)
	}
	if strings.Contains(configText, "secret-token") {
		t.Fatal("config contains the provider token")
	}
	for _, want := range []string{
		`model_name: "glm-5.3:free"`,
		`model: "openai/glm-5.3:free"`,
		`api_base: "https://api.unorouter.com/v1"`,
		`api_key: "os.environ/UNO_API_KEY"`,
		"max_input_tokens: 1000000",
		"max_output_tokens: 128000",
		"supports_function_calling: true",
		"supports_vision: false",
		"supports_reasoning: true",
	} {
		if !strings.Contains(configText, want) {
			t.Errorf("generated config missing %q", want)
		}
	}
	if strings.Count(configText, "  - model_name:") != 4 {
		t.Fatalf("generated model count = %d, want 4", strings.Count(configText, "  - model_name:"))
	}
	if strings.Index(configText, beginMarker) > strings.Index(configText, endMarker) {
		t.Fatal("markers are reversed")
	}

	// A second refresh replaces the block instead of duplicating it.
	before := append([]byte(nil), configData...)
	if _, err := refresh(t.Context(), opts); err != nil {
		t.Fatalf("second refresh: %v", err)
	}
	again, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read config after second refresh: %v", err)
	}
	if string(again) != string(before) {
		t.Fatal("refresh output changed on identical input")
	}
}

func TestRefreshWarnsWhenModelsDevFails(t *testing.T) {
	t.Parallel()
	modelsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusOK, `{"object":"list","data":[{"id":"one","context_length":1000,"max_output_tokens":100,"supported_endpoint_types":["openai"]}]}`)
	}))
	t.Cleanup(modelsSrv.Close)
	catalogSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusOK, `{"models":[{"model_name":"one","type":"text","chat":true,"tags":["Tools"],"supported_endpoint_types":["openai"]}]}`)
	}))
	t.Cleanup(catalogSrv.Close)
	modelsDevSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusBadGateway, "down")
	}))
	t.Cleanup(modelsDevSrv.Close)

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "overrides.json"), `{"models":{}}`)
	writeTestFile(t, filepath.Join(dir, "config.yaml"), beginMarker+"\n"+endMarker+"\n")
	summary, err := refresh(t.Context(), options{
		modelsURL:         modelsSrv.URL,
		catalogURL:        catalogSrv.URL,
		modelsDevURL:      modelsDevSrv.URL,
		overridesPath:     filepath.Join(dir, "overrides.json"),
		litellmConfigPath: filepath.Join(dir, "config.yaml"),
		acodeModelsPath:   filepath.Join(dir, "seed.json"),
		baseURL:           defaultBaseURL,
		timeout:           5 * time.Second,
	})
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if summary.included != 1 {
		t.Fatalf("included = %d, want 1", summary.included)
	}
	if len(summary.warnings) != 1 || !strings.Contains(summary.warnings[0], "models.dev fallback unavailable") {
		t.Fatalf("warnings = %v", summary.warnings)
	}
}

func TestRefreshRejectsUnknownOverrideAndMissingMarkers(t *testing.T) {
	t.Parallel()
	modelsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusOK, `{"object":"list","data":[{"id":"one","context_length":1000,"supported_endpoint_types":["openai"]}]}`)
	}))
	t.Cleanup(modelsSrv.Close)
	catalogSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusOK, `{"models":[{"model_name":"one","type":"text","chat":true,"tags":["Tools"],"supported_endpoint_types":["openai"]}]}`)
	}))
	t.Cleanup(catalogSrv.Close)

	baseOpts := func(t *testing.T) options {
		t.Helper()
		dir := t.TempDir()
		return options{
			modelsURL:         modelsSrv.URL,
			catalogURL:        catalogSrv.URL,
			modelsDevURL:      "",
			overridesPath:     filepath.Join(dir, "overrides.json"),
			litellmConfigPath: filepath.Join(dir, "config.yaml"),
			acodeModelsPath:   filepath.Join(dir, "seed.json"),
			baseURL:           defaultBaseURL,
			timeout:           5 * time.Second,
		}
	}

	t.Run("unknown override", func(t *testing.T) {
		opts := baseOpts(t)
		writeTestFile(t, opts.overridesPath, `{"models":{"typo":{"enabled":true}}}`)
		writeTestFile(t, opts.litellmConfigPath, beginMarker+"\n"+endMarker+"\n")
		if _, err := refresh(t.Context(), opts); err == nil || !strings.Contains(err.Error(), "override model") {
			t.Fatalf("refresh error = %v, want unknown override model", err)
		}
	})
	t.Run("invalid override value", func(t *testing.T) {
		opts := baseOpts(t)
		writeTestFile(t, opts.overridesPath, `{"models":{"one":{"context_window":0}}}`)
		writeTestFile(t, opts.litellmConfigPath, beginMarker+"\n"+endMarker+"\n")
		if _, err := refresh(t.Context(), opts); err == nil || !strings.Contains(err.Error(), "context_window") {
			t.Fatalf("refresh error = %v, want invalid context_window", err)
		}
	})
	t.Run("missing marker", func(t *testing.T) {
		opts := baseOpts(t)
		writeTestFile(t, opts.overridesPath, `{"models":{}}`)
		writeTestFile(t, opts.litellmConfigPath, "general_settings: {}\n")
		if _, err := refresh(t.Context(), opts); err == nil || !strings.Contains(err.Error(), "marker") {
			t.Fatalf("refresh error = %v, want missing marker", err)
		}
	})
}

func TestRefreshWarnsWhenModelsDevProviderIsAbsent(t *testing.T) {
	t.Parallel()
	modelsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusOK, `{"object":"list","data":[{"id":"one","context_length":1000,"supported_endpoint_types":["openai"]}]}`)
	}))
	t.Cleanup(modelsSrv.Close)
	catalogSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusOK, `{"models":[{"model_name":"one","type":"text","chat":true,"tags":["Tools"],"supported_endpoint_types":["openai"]}]}`)
	}))
	t.Cleanup(catalogSrv.Close)
	modelsDevSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusOK, `{"anthropic":{"npm":"@ai-sdk/anthropic","api":"https://api.anthropic.com/v1","models":{"claude":{"name":"Claude","tool_call":true,"limit":{"context":1000},"modalities":{"output":["text"]}}}}`)
	}))
	t.Cleanup(modelsDevSrv.Close)

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "overrides.json"), `{"models":{}}`)
	writeTestFile(t, filepath.Join(dir, "config.yaml"), beginMarker+"\n"+endMarker+"\n")
	summary, err := refresh(t.Context(), options{
		modelsURL:         modelsSrv.URL,
		catalogURL:        catalogSrv.URL,
		modelsDevURL:      modelsDevSrv.URL,
		overridesPath:     filepath.Join(dir, "overrides.json"),
		litellmConfigPath: filepath.Join(dir, "config.yaml"),
		acodeModelsPath:   filepath.Join(dir, "seed.json"),
		baseURL:           defaultBaseURL,
		timeout:           5 * time.Second,
	})
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if summary.included != 1 {
		t.Fatalf("included = %d, want 1", summary.included)
	}
	if len(summary.warnings) != 1 || !strings.Contains(summary.warnings[0], "models.dev fallback unavailable") {
		t.Fatalf("warnings = %v", summary.warnings)
	}
}

const testEffortModelsFixture = `{
  "object": "list",
  "data": [
    {"id":"alpha","object":"model","context_length":1000,"max_output_tokens":100,"supported_endpoint_types":["openai"]},
    {"id":"alpha:free","object":"model","context_length":1000,"max_output_tokens":100,"supported_endpoint_types":["openai"]},
    {"id":"beta:free","object":"model","context_length":1000,"max_output_tokens":100,"supported_endpoint_types":["openai"]},
    {"id":"gamma","object":"model","context_length":1000,"max_output_tokens":100,"supported_endpoint_types":["openai"]},
    {"id":"seed-wins","object":"model","context_length":1000,"max_output_tokens":100,"supported_endpoint_types":["openai"]},
    {"id":"override-only","object":"model","context_length":1000,"max_output_tokens":100,"supported_endpoint_types":["openai"]},
    {"id":"not-reasoning","object":"model","context_length":1000,"max_output_tokens":100,"supported_endpoint_types":["openai"]},
    {"id":"no-efforts","object":"model","context_length":1000,"max_output_tokens":100,"supported_endpoint_types":["openai"]}
  ]
}`

const testEffortPricingFixture = `{
  "models": [
    {"model_name":"alpha","type":"text","chat":true,"tags":["Text","Tools","Reasoning"],"supported_endpoint_types":["openai"],"input_price":0,"output_price":0},
    {"model_name":"alpha:free","type":"text","chat":true,"tags":["Text","Tools","Reasoning"],"supported_endpoint_types":["openai"],"input_price":0,"output_price":0},
    {"model_name":"beta:free","type":"text","chat":true,"tags":["Text","Tools","Reasoning"],"supported_endpoint_types":["openai"],"input_price":0,"output_price":0},
    {"model_name":"gamma","type":"text","chat":true,"tags":["Text","Tools","Reasoning"],"supported_endpoint_types":["openai"],"input_price":0,"output_price":0},
    {"model_name":"seed-wins","type":"text","chat":true,"tags":["Text","Tools","Reasoning"],"supported_endpoint_types":["openai"],"input_price":0,"output_price":0},
    {"model_name":"override-only","type":"text","chat":true,"tags":["Text","Tools","Reasoning"],"supported_endpoint_types":["openai"],"input_price":0,"output_price":0},
    {"model_name":"not-reasoning","type":"text","chat":true,"tags":["Text","Tools"],"supported_endpoint_types":["openai"],"input_price":0,"output_price":0},
    {"model_name":"no-efforts","type":"text","chat":true,"tags":["Text","Tools","Reasoning"],"supported_endpoint_types":["openai"],"input_price":0,"output_price":0}
  ]
}`

const testEffortModelsDevFixture = `{
  "unorouter": {
    "npm": "@ai-sdk/openai-compatible",
    "api": "https://api.unorouter.com/v1",
    "models": {
      "seed-wins": {
        "name": "Seed Wins",
        "tool_call": true,
        "reasoning": true,
        "reasoning_options": [{"type":"effort","values":["low","medium"]}],
        "limit": {"context": 1000, "output": 100},
        "modalities": {"input":["text"],"output":["text"]}
      }
    }
  },
  "p1": {
    "models": {
      "alpha": {"reasoning_options":[{"type":"effort","values":["low","high"]}]},
      "beta": {"reasoning_options":[{"type":"effort","values":["low","medium","high"]}]},
      "gamma": {"reasoning_options":[{"type":"effort","values":["low","high"]}]},
      "seed-wins": {"reasoning_options":[{"type":"effort","values":["low","medium","high","xhigh","max"]}]},
      "not-reasoning": {"reasoning_options":[{"type":"effort","values":["low","high"]}]},
      "no-efforts": {"reasoning_options":[{"type":"toggle"}]}
    }
  },
  "p2": {
    "models": {
      "alpha": {"reasoning_options":[{"type":"effort","values":["high","low"]}]},
      "beta": {"reasoning_options":[{"type":"effort","values":["low","medium","high"]}]},
      "gamma": {"reasoning_options":[{"type":"effort","values":["low","medium","high"]}]}
    }
  },
  "p3": {
    "models": {
      "alpha": {"reasoning_options":[{"type":"effort","values":["low","high"]}]},
      "gamma": {"reasoning_options":[{"type":"effort","values":["low","high"]}]},
      "override-only": {"reasoning_options":[{"type":"effort","values":["low","high"]}]}
    }
  }
}`

func TestIndexModelsDevEfforts(t *testing.T) {
	t.Parallel()
	catalog := modelsDevEffortCatalog{
		"one": {Models: map[string]modelsDevEffortModel{
			"majority": {ReasoningOptions: []modelsDevReasoningOption{{Type: "effort", Values: []string{"low", "high"}}}},
			"tie":      {ReasoningOptions: []modelsDevReasoningOption{{Type: "effort", Values: []string{"low", "high"}}}},
			"lex":      {ReasoningOptions: []modelsDevReasoningOption{{Type: "effort", Values: []string{"low", "high"}}}},
			"weird":    {ReasoningOptions: []modelsDevReasoningOption{{Type: "effort", Values: []string{"default", "low", "", "Low"}}}},
			"many":     {ReasoningOptions: []modelsDevReasoningOption{{Type: "effort", Values: manyEfforts(20)}}},
		}},
		"two": {Models: map[string]modelsDevEffortModel{
			"majority": {ReasoningOptions: []modelsDevReasoningOption{{Type: "effort", Values: []string{"high", "low"}}}},
			"tie":      {ReasoningOptions: []modelsDevReasoningOption{{Type: "effort", Values: []string{"low", "medium", "high"}}}},
			"lex":      {ReasoningOptions: []modelsDevReasoningOption{{Type: "effort", Values: []string{"medium", "high"}}}},
			"toggle":   {ReasoningOptions: []modelsDevReasoningOption{{Type: "toggle"}}},
		}},
	}
	index := indexModelsDevEfforts(catalog)
	want := map[string]string{
		"majority": "high,low",
		"tie":      "high,low",
		"lex":      "high,low",
		"weird":    "low",
	}
	if got := len(index["many"]); got != model.MaxReasoningEfforts {
		t.Errorf("many efforts = %d, want %d", got, model.MaxReasoningEfforts)
	}
	delete(index, "many")
	if len(index) != len(want) {
		t.Fatalf("index = %v, want %d entries", index, len(want))
	}
	for id, wantValues := range want {
		if got := strings.Join(index[id], ","); got != wantValues {
			t.Errorf("index[%q] = %q, want %q", id, got, wantValues)
		}
	}
}

func manyEfforts(n int) []string {
	values := make([]string, 0, n)
	for i := range n {
		values = append(values, fmt.Sprintf("level%02d", i))
	}
	return values
}

func TestDerivedEffortsFallsBackFromFreeAlias(t *testing.T) {
	t.Parallel()
	index := map[string][]string{
		"alpha":      {"low", "high"},
		"alpha:free": {"high"},
		"other:free": {"low"},
	}
	cases := []struct {
		id   string
		want string
	}{
		{id: "alpha", want: "low,high"},
		{id: "alpha:free", want: "high"},
		{id: "other:free", want: "low"},
		{id: "missing:free", want: ""},
		{id: "missing", want: ""},
	}
	for _, tc := range cases {
		if got := strings.Join(derivedEfforts(index, tc.id), ","); got != tc.want {
			t.Errorf("derivedEfforts(%q) = %q, want %q", tc.id, got, tc.want)
		}
	}
}

func TestRefreshDerivesReasoningEfforts(t *testing.T) {
	t.Parallel()
	modelsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusOK, testEffortModelsFixture)
	}))
	t.Cleanup(modelsSrv.Close)
	catalogSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusOK, testEffortPricingFixture)
	}))
	t.Cleanup(catalogSrv.Close)
	modelsDevSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeTestJSON(w, http.StatusOK, testEffortModelsDevFixture)
	}))
	t.Cleanup(modelsDevSrv.Close)

	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "overrides.json"), `{
  "models": {
    "override-only": {"reasoning_efforts": ["high"]}
  }
}`)
	writeTestFile(t, filepath.Join(dir, "config.yaml"), beginMarker+"\n"+endMarker+"\n")
	seedPath := filepath.Join(dir, "seed.json")
	summary, err := refresh(t.Context(), options{
		modelsURL:         modelsSrv.URL,
		catalogURL:        catalogSrv.URL,
		modelsDevURL:      modelsDevSrv.URL,
		overridesPath:     filepath.Join(dir, "overrides.json"),
		litellmConfigPath: filepath.Join(dir, "config.yaml"),
		acodeModelsPath:   seedPath,
		baseURL:           defaultBaseURL,
		timeout:           5 * time.Second,
	})
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if len(summary.warnings) != 0 {
		t.Fatalf("warnings = %v, want none", summary.warnings)
	}
	seedData, err := os.ReadFile(seedPath)
	if err != nil {
		t.Fatalf("read seed: %v", err)
	}
	var seed seedDocument
	if err := jsonv2.Unmarshal(seedData, &seed, jsonv2.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("seed does not match the acode seed schema: %v\n%s", err, seedData)
	}
	want := map[string]string{
		"alpha":         "high,low",
		"alpha:free":    "high,low",
		"beta:free":     "high,low,medium",
		"gamma":         "high,low",
		"seed-wins":     "low,medium",
		"override-only": "high",
		"not-reasoning": "",
		"no-efforts":    "",
	}
	if len(seed.Models) != len(want) {
		t.Fatalf("seed models = %d, want %d", len(seed.Models), len(want))
	}
	for id, wantValues := range want {
		entry, ok := seed.Models[id]
		if !ok {
			t.Fatalf("seed missing %q", id)
		}
		if got := strings.Join(entry.ReasoningEfforts, ","); got != wantValues {
			t.Errorf("%s efforts = %q, want %q", id, got, wantValues)
		}
	}
}

func writeTestJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func writeTestFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
