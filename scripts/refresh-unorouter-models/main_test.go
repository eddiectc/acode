package main

import (
	"bytes"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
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
      },
      "override-included": {
        "cost": {"input": 0.125, "output": 0.25, "cache_read": 0, "cache_write": 0.02}
      }
    }
  }
}`

const testPricingFixture = `{
  "models": [
    {"model_name":"glm-5.3:free","type":"text","chat":true,"tags":["Text","Tools","Reasoning"],"supported_endpoint_types":["openai"],"input_price":0.5,"output_price":1.25,"cache_read_price":0.05,"cache_write_price":0.8},
    {"model_name":"vision-model","type":"text","chat":true,"tags":["Text","Tools","Vision","Reasoning"],"supported_endpoint_types":["openai"],"input_price":0.15,"output_price":0.6,"cache_read_price":0},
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
    "disabled": {"enabled": false},
    "endpoint-other": {"dialect": "anthropic", "base_url": "https://messages.example/v1"}
  }
}`)
	configPath := filepath.Join(dir, "config.yaml")
	writeTestFile(t, configPath, "# header\n\ngeneral_settings:\n  master_key: os.environ/LITELLM_MASTER_KEY\n\n"+beginMarker+"\n"+endMarker+"\n\n# trailing comment\n")

	opts := options{
		modelsURL:         modelsSrv.URL + "/v1/models",
		catalogURL:        catalogSrv.URL + "/api/pricing/catalog",
		modelsDevURL:      modelsDevSrv.URL + "/api.json",
		overridesPath:     overridesPath,
		litellmConfigPath: configPath,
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
	deployments := readDeployments(t, configData, defaultBaseURL)
	var ids []string
	for _, deployment := range deployments {
		ids = append(ids, deployment.Name)
	}
	if want := []string{"dev-fallback", "glm-5.3:free", "override-included", "vision-model"}; !slices.Equal(ids, want) {
		t.Fatalf("deployment IDs = %v, want %v", ids, want)
	}
	catalog := loadDeploymentCatalog(t, deployments)
	wantModels := []model.CatalogModel{
		{ID: "dev-fallback", Name: "Dev Fallback", Dialect: model.DialectChat, BaseURL: defaultBaseURL,
			ContextWindow: 300_000, InputLimit: 300_000, OutputLimit: 50_000, ToolCall: true, ImageInput: true,
			Reasoning: true, ReasoningEfforts: []string{"low", "high"}},
		{ID: "glm-5.3:free", Name: "glm-5.3:free", Dialect: model.DialectChat, BaseURL: defaultBaseURL,
			ContextWindow: 1_000_000, InputLimit: 1_000_000, OutputLimit: 128_000, ToolCall: true, Reasoning: true,
			Cost: &model.CatalogCost{InputMicroUSD: 500_000, OutputMicroUSD: 1_250_000,
				CacheReadMicroUSD: new(int64(50_000)), CacheWriteMicroUSD: new(int64(800_000))}},
		{ID: "override-included", Name: "Override Model", Dialect: model.DialectChat, BaseURL: defaultBaseURL,
			ContextWindow: 1_000_000, InputLimit: 1_000_000, OutputLimit: 64_000, ToolCall: true, ImageInput: true,
			Reasoning: true, ReasoningEfforts: []string{"low", "high"},
			Cost: &model.CatalogCost{InputMicroUSD: 125_000, OutputMicroUSD: 250_000,
				CacheReadMicroUSD: new(int64(0)), CacheWriteMicroUSD: new(int64(20_000))}},
		{ID: "vision-model", Name: "vision-model", Dialect: model.DialectChat, BaseURL: defaultBaseURL,
			ContextWindow: 200_000, InputLimit: 200_000, OutputLimit: 200_000, ToolCall: true, ImageInput: true, Reasoning: true,
			Cost: &model.CatalogCost{InputMicroUSD: 150_000, OutputMicroUSD: 600_000, CacheReadMicroUSD: new(int64(0))}},
	}
	for _, want := range wantModels {
		want.Provider = "unorouter"
		if got := catalog.Models[want.ID]; !reflect.DeepEqual(got, want) {
			t.Errorf("SDK model %q = %+v (cost %+v), want %+v (cost %+v)", want.ID, got, got.Cost, want, want.Cost)
		}
	}

	// A second refresh replaces the block instead of duplicating it.
	before := configData
	if _, err := refresh(t.Context(), opts); err != nil {
		t.Fatalf("second refresh: %v", err)
	}
	again, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read config after second refresh: %v", err)
	}
	if !bytes.Equal(again, before) {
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
			baseURL:           defaultBaseURL,
			timeout:           5 * time.Second,
		}
	}

	for _, tc := range []struct {
		name, id, overrides, key string
		sdkError                 bool
	}{
		{name: "unknown override model", id: "typo", overrides: `{"dialect":"gemini"}`},
		{name: "invalid context", id: "one", overrides: `{"context_window":0}`, key: "context_window"},
		{name: "unknown dialect", id: "one", overrides: `{"enabled":false,"dialect":"openai"}`, key: "dialect", sdkError: true},
		{name: "empty dialect", id: "one", overrides: `{"dialect":""}`, key: "dialect", sdkError: true},
		{name: "null dialect", id: "one", overrides: `{"dialect":null}`, key: "dialect", sdkError: true},
		{name: "null base URL", id: "one", overrides: `{"base_url":null}`, key: "base_url", sdkError: true},
		{name: "empty base URL", id: "one", overrides: `{"dialect":"anthropic","base_url":""}`, key: "base_url", sdkError: true},
		{name: "http base URL", id: "one", overrides: `{"base_url":"http://127.0.0.1:9000/v1"}`, key: "base_url", sdkError: true},
		{name: "credentials in base URL", id: "one", overrides: `{"base_url":"https://user:secret@example.com/v1"}`, key: "base_url", sdkError: true},
		{name: "query in base URL", id: "one", overrides: `{"base_url":"https://example.com/v1?key=secret"}`, key: "base_url", sdkError: true},
		{name: "fragment in base URL", id: "one", overrides: `{"base_url":"https://example.com/v1#secret"}`, key: "base_url", sdkError: true},
		{name: "unknown override key", id: "one", overrides: `{"base": "https://example.com"}`, key: "base"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := baseOpts(t)
			writeTestFile(t, opts.overridesPath, fmt.Sprintf(`{"models":{%q:%s}}`, tc.id, tc.overrides))
			original := beginMarker + "\n" + endMarker + "\n"
			writeTestFile(t, opts.litellmConfigPath, original)
			_, err := refresh(t.Context(), opts)
			if err == nil || !strings.Contains(err.Error(), tc.key) ||
				(!strings.Contains(err.Error(), `"`+tc.id+`"`) && !strings.Contains(err.Error(), `/models/`+tc.id)) {
				t.Fatalf("refresh error = %v, want model %q and key %q", err, tc.id, tc.key)
			}
			if tc.sdkError && !errors.Is(err, model.ErrModelUnavailable) {
				t.Errorf("refresh error = %v, want SDK validation error", err)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Errorf("refresh error leaked credentials: %v", err)
			}
			if got := string(readTestFile(t, opts.litellmConfigPath)); got != original {
				t.Errorf("invalid overrides changed config: %q", got)
			}
		})
	}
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
    {"id":"provider-wins","object":"model","context_length":1000,"max_output_tokens":100,"supported_endpoint_types":["openai"]},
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
    {"model_name":"provider-wins","type":"text","chat":true,"tags":["Text","Tools","Reasoning"],"supported_endpoint_types":["openai"],"input_price":0,"output_price":0},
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
      "provider-wins": {
        "name": "Provider Wins",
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
      "provider-wins": {"reasoning_options":[{"type":"effort","values":["low","medium","high","xhigh","max"]}]},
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
    "override-only": {"reasoning_efforts": ["high"]},
    "gamma": {"reasoning_efforts": []}
  }
}`)
	writeTestFile(t, filepath.Join(dir, "config.yaml"), beginMarker+"\n"+endMarker+"\n")
	summary, err := refresh(t.Context(), options{
		modelsURL:         modelsSrv.URL,
		catalogURL:        catalogSrv.URL,
		modelsDevURL:      modelsDevSrv.URL,
		overridesPath:     filepath.Join(dir, "overrides.json"),
		litellmConfigPath: filepath.Join(dir, "config.yaml"),
		baseURL:           defaultBaseURL,
		timeout:           5 * time.Second,
	})
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if len(summary.warnings) != 0 {
		t.Fatalf("warnings = %v, want none", summary.warnings)
	}
	deployments := readDeployments(t, readTestFile(t, filepath.Join(dir, "config.yaml")), defaultBaseURL)
	want := map[string][]string{
		"alpha":         {"high", "low"},
		"alpha:free":    {"high", "low"},
		"beta:free":     {"high", "low", "medium"},
		"gamma":         {},
		"provider-wins": {"low", "medium"},
		"override-only": {"high"},
		"not-reasoning": {},
		"no-efforts":    {},
	}
	if len(deployments) != len(want) {
		t.Fatalf("deployments = %d, want %d", len(deployments), len(want))
	}
	for i, deployment := range deployments {
		var info map[string]jsontext.Value
		if err := jsonv2.Unmarshal(deployment.Info, &info); err != nil {
			t.Fatalf("decode model_info for %q: %v", deployment.Name, err)
		}
		raw := info["reasoning_effort_levels"]
		var efforts []string
		if err := jsonv2.Unmarshal(raw, &efforts); err != nil || raw.Kind() != '[' {
			t.Fatalf("%s reasoning_effort_levels = %s (%v), want an explicit list", deployment.Name, raw, err)
		}
		if expected, ok := want[deployment.Name]; !ok || !slices.Equal(efforts, expected) {
			t.Errorf("%s efforts = %v, want %v", deployment.Name, efforts, expected)
		}
		// Model cost metadata on the gateway can also advertise mapped flags.
		// The explicit list, including [], must take precedence.
		info["supports_max_reasoning_effort"] = jsontext.Value("true")
		encoded, err := jsonv2.Marshal(info)
		if err != nil {
			t.Fatalf("encode gateway metadata for %q: %v", deployment.Name, err)
		}
		deployments[i].Info = encoded
	}
	catalog := loadDeploymentCatalog(t, deployments)
	if got := catalog.Models["gamma"]; !got.Reasoning || len(got.ReasoningEfforts) != 0 {
		t.Errorf("explicit empty override should retain reasoning but not efforts: %+v", got)
	}
	if got := catalog.Models["no-efforts"]; !got.Reasoning || len(got.ReasoningEfforts) != 0 {
		t.Errorf("missing derived efforts should not inherit gateway effort flags: %+v", got)
	}
	if got := catalog.Models["alpha"]; !slices.Equal(got.ReasoningEfforts, []string{"low", "high"}) {
		t.Errorf("normalized alpha efforts = %v, want [low high]", got.ReasoningEfforts)
	}
	if got := catalog.Models["alpha"].Cost; !reflect.DeepEqual(got, &model.CatalogCost{}) {
		t.Errorf("free model cost = %+v, want explicit zero base rates", got)
	}
}

func TestRefreshPublishesIndependentRoutes(t *testing.T) {
	// Start with only the default LiteLLM config, then opt into manual overrides.
	dir := t.TempDir()
	t.Setenv("ACODE_STACK_DIR", dir)
	t.Setenv("UNO_API_KEY", "")
	const rootBase = "https://openai.example/v1"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models":
			writeTestJSON(w, http.StatusOK, `{"data":[
				{"id":"both","context_length":1000},
				{"id":"multi-protocol","context_length":1000,"supported_endpoint_types":["openai","anthropic","gemini","openai-response"]},
				{"id":"dialect-only","context_length":1000,"supported_endpoint_types":["openai","gemini"]},
				{"id":"url-only","context_length":1000,"supported_endpoint_types":["openai","gemini"]},
				{"id":"responses","context_length":1000,"supported_endpoint_types":["openai"]},
				{"id":"gemini[1m]:free","context_length":1000,"supported_endpoint_types":["gemini","openai"]},
				{"id":"vendor/gemini?preview","context_length":1000,"supported_endpoint_types":["gemini","openai"]},
				{"id":"claude-chat-only","context_length":1000,"supported_endpoint_types":["anthropic","openai"]},
				{"id":"claude-native","context_length":1000},
				{"id":"messages","context_length":1000,"supported_endpoint_types":["gemini","openai","anthropic"]},
				{"id":"gemini-native","context_length":1000}
			]}`)
		case "/prices":
			writeTestJSON(w, http.StatusOK, `{"models":[
				{"model_name":"both","chat":true,"tags":["Tools"]},
				{"model_name":"multi-protocol","chat":true,"tags":["Tools"]},
				{"model_name":"dialect-only","chat":true,"tags":["Tools"]},
				{"model_name":"url-only","chat":true,"tags":["Tools"]},
				{"model_name":"responses","chat":true,"tags":["Tools"],"supported_endpoint_types":["openai","openai-response"]},
				{"model_name":"gemini[1m]:free","chat":true,"tags":["Tools"],"supported_endpoint_types":[]},
				{"model_name":"vendor/gemini?preview","chat":true,"tags":["Tools"]},
				{"model_name":"claude-chat-only","vendor":"Anthropic","chat":true,"tags":["Tools"],"supported_endpoint_types":["openai","openai-response-compact"]},
				{"model_name":"claude-native","vendor":"Anthropic","chat":true,"tags":["Tools"],"supported_endpoint_types":["openai-response","gemini","openai","anthropic"]},
				{"model_name":"messages","chat":true,"tags":["Tools"]},
				{"model_name":"gemini-native","vendor":"Google","chat":true,"tags":["Tools"],"supported_endpoint_types":["openai-response","anthropic","openai","gemini"]}
			]}`)
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	litellmDir := filepath.Join(dir, "compose", "litellm")
	if err := os.MkdirAll(litellmDir, 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(litellmDir, "config.yaml")
	writeTestFile(t, configPath, beginMarker+"\nmodel_list: []\n"+endMarker+"\n")
	args := []string{"-models-url", server.URL + "/models", "-catalog-url", server.URL + "/prices", "-models-dev-url=", "-base-url", rootBase}
	var stdout, stderr bytes.Buffer
	if code := run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("run without overrides = %d, stderr = %s", code, &stderr)
	}
	generated := readTestFile(t, configPath)
	type route struct {
		id, base string
		dialect  model.Dialect
	}
	checkRoutes := func(catalog model.Catalog, routes []route) {
		t.Helper()
		for _, want := range routes {
			if got := catalog.Models[want.id]; !got.Usable() || got.Dialect != want.dialect || got.BaseURL != want.base {
				t.Errorf("SDK model %q = %+v, want %s at %s", want.id, got, want.dialect, want.base)
			}
		}
	}
	const geminiBase = "https://openai.example/v1beta/models/"
	checkRoutes(loadDeploymentCatalog(t, readDeployments(t, generated, rootBase)), []route{
		{"both", rootBase, model.DialectChat},
		{"multi-protocol", rootBase, model.DialectResponses},
		{"dialect-only", geminiBase + "dialect-only", model.DialectGemini},
		{"url-only", geminiBase + "url-only", model.DialectGemini},
		{"responses", rootBase, model.DialectResponses},
		{"gemini[1m]:free", geminiBase + "gemini%5B1m%5D:free", model.DialectGemini},
		{"vendor/gemini?preview", rootBase, model.DialectChat},
		{"claude-chat-only", rootBase, model.DialectChat},
		{"claude-native", rootBase, model.DialectAnthropic},
		{"messages", rootBase, model.DialectAnthropic},
		{"gemini-native", geminiBase + "gemini-native", model.DialectGemini},
	})

	stderr.Reset()
	if code := run(append(slices.Clone(args), "-overrides="), io.Discard, &stderr); code != 2 {
		t.Errorf("run with empty overrides path = %d, want 2; stderr = %s", code, &stderr)
	}
	if got := readTestFile(t, configPath); !bytes.Equal(got, generated) {
		t.Error("empty explicit overrides path changed the gateway config")
	}

	overridesPath := filepath.Join(dir, "overrides.json")
	args = append(args, "-overrides", overridesPath)
	stderr.Reset()
	if code := run(args, io.Discard, &stderr); code != 1 || !strings.Contains(stderr.String(), overridesPath) {
		t.Fatalf("run with missing overrides = %d, stderr = %s; want exit 1 and path %q", code, &stderr, overridesPath)
	}
	if got := readTestFile(t, configPath); !bytes.Equal(got, generated) {
		t.Error("missing explicit overrides changed the gateway config")
	}

	writeTestFile(t, overridesPath, `{"models":{
		"dialect-only":{"dialect":"anthropic"},
		"url-only":{"base_url":"https://native.example/v1"},
		"both":{"dialect":"gemini","base_url":"https://native.example/v1beta/models/both"},
		"responses":{"dialect":"openai-chat"},
		"claude-native":{"dialect":"gemini"}
	}}`)
	stdout.Reset()
	stderr.Reset()
	if code := run(args, &stdout, &stderr); code != 0 {
		t.Fatalf("run with overrides = %d, stderr = %s", code, &stderr)
	}
	checkRoutes(loadDeploymentCatalog(t, readDeployments(t, readTestFile(t, configPath), rootBase)), []route{
		{"dialect-only", rootBase, model.DialectAnthropic},
		{"url-only", "https://native.example/v1", model.DialectGemini},
		{"both", "https://native.example/v1beta/models/both", model.DialectGemini},
		{"responses", rootBase, model.DialectChat},
		{"claude-native", geminiBase + "claude-native", model.DialectGemini},
	})
	if got := stdout.String(); !strings.Contains(got, "; wrote "+configPath+"\n") {
		t.Errorf("stdout = %q, want only the LiteLLM output path", got)
	}
	if files, err := os.ReadDir(filepath.Join(dir, "compose")); err != nil || len(files) != 1 || files[0].Name() != "litellm" {
		t.Errorf("compose entries = %v (%v), want only litellm", files, err)
	}
	if files, err := os.ReadDir(litellmDir); err != nil || len(files) != 1 || files[0].Name() != "config.yaml" {
		t.Errorf("litellm entries = %v (%v), want only config.yaml", files, err)
	}
	stderr.Reset()
	if code := run([]string{"-acode-models=unused"}, io.Discard, &stderr); code != 2 {
		t.Errorf("removed -acode-models flag returned %d, want 2; stderr = %s", code, &stderr)
	}
}

type testDeployment struct {
	Name string         `json:"model_name"`
	Info jsontext.Value `json:"model_info"`
}

// readDeployments extracts the generated one-line mappings, not arbitrary YAML.
func readDeployments(t *testing.T, config []byte, upstreamBase string) []testDeployment {
	t.Helper()
	_, tail, ok := strings.Cut(string(config), beginMarker+"\nmodel_list:\n")
	if !ok {
		t.Fatal("config missing generated model_list start")
	}
	block, _, ok := strings.Cut(tail, endMarker)
	if !ok {
		t.Fatal("config missing generated model_list end")
	}
	lines := strings.Split(strings.TrimSuffix(block, "\n"), "\n")
	if len(lines)%3 != 0 {
		t.Fatalf("malformed model_list block: %s", block)
	}
	var deployments []testDeployment
	for row := range slices.Chunk(lines, 3) {
		rawName, ok := strings.CutPrefix(row[0], "  - model_name: ")
		var id string
		if !ok || jsonv2.Unmarshal([]byte(rawName), &id) != nil || id == "" {
			t.Fatalf("malformed model_name line: %s", row[0])
		}
		wantParams := fmt.Sprintf(`    litellm_params: {model: %q, api_base: %q, api_key: "os.environ/UNO_API_KEY"}`, "openai/"+id, upstreamBase)
		if row[1] != wantParams {
			t.Errorf("params for %q = %s, want %s", id, row[1], wantParams)
		}
		info, ok := strings.CutPrefix(row[2], "    model_info: ")
		if !ok || !jsontext.Value(info).IsValid() {
			t.Fatalf("model_info for %q is not inline JSON: %s", id, row[2])
		}
		deployments = append(deployments, testDeployment{Name: id, Info: jsontext.Value(info)})
	}
	return deployments
}

func loadDeploymentCatalog(t *testing.T, deployments []testDeployment) model.Catalog {
	t.Helper()
	body, err := jsonv2.Marshal(struct {
		Data []testDeployment `json:"data"`
	}{deployments})
	if err != nil {
		t.Fatalf("encode /model/info response: %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/model/info" {
			t.Errorf("unexpected SDK request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeTestJSON(w, http.StatusOK, string(body))
	}))
	t.Cleanup(server.Close)
	source, err := model.NewLiteLLMModelInfoSource(model.LiteLLMModelInfoOptions{
		URL: server.URL + "/model/info", StateDir: t.TempDir(), UserAgent: "acode-test", Client: server.Client(),
	})
	if err != nil {
		t.Fatalf("create SDK source: %v", err)
	}
	catalog, err := source.Load(t.Context(), "unorouter")
	if err != nil {
		t.Fatalf("load SDK catalog from generated model_info: %v", err)
	}
	if got := len(catalog.Usable()); got != len(deployments) {
		t.Errorf("usable models = %d, want %d; catalog: %+v", got, len(deployments), catalog.Models)
	}
	return catalog
}

func readTestFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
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
