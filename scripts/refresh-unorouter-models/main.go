// Command refresh-unorouter-models refreshes the unorouter model registry from
// unorouter's public endpoints, merges optional models.dev fallback metadata
// and operator overrides, and writes the LiteLLM model_list block plus the
// acode provider models seed file.
package main

import (
	"bytes"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/eddiectc/aharness/model"
)

const (
	defaultModelsURL     = "https://api.unorouter.com/v1/models"
	defaultCatalogURL    = "https://api.unorouter.com/api/pricing/catalog"
	defaultModelsDevURL  = "https://models.dev/api.json"
	defaultBaseURL       = "https://api.unorouter.com/v1"
	defaultTimeout       = 30 * time.Second
	maxResponseBytes     = 16 << 20
	seedVersion          = 1
	seedProvider         = "unorouter"
	beginMarker          = "# BEGIN GENERATED unorouter model_list (scripts/refresh-unorouter-models)"
	endMarker            = "# END GENERATED unorouter model_list (scripts/refresh-unorouter-models)"
	composeOverridePath  = "compose/acode/unorouter-overrides.json"
	composeConfigPath    = "compose/litellm/config.yaml"
	composeAcodeSeedPath = "compose/acode/unorouter-models.json"
)

// options configures one refresh run.
type options struct {
	modelsURL         string
	catalogURL        string
	modelsDevURL      string
	overridesPath     string
	litellmConfigPath string
	acodeModelsPath   string
	baseURL           string
	token             string
	timeout           time.Duration
}

// buildSummary reports what one refresh kept and dropped.
type buildSummary struct {
	included     int
	skipped      map[string]int
	warnings     []string
	models       []model.CatalogModel
	litellmBlock string
	seedJSON     []byte
}

type unorouterModelsResponse struct {
	Data []unorouterModelEntry `json:"data"`
}

type unorouterModelEntry struct {
	ID                     string   `json:"id"`
	ContextLength          int      `json:"context_length"`
	MaxOutputTokens        int      `json:"max_output_tokens"`
	SupportedEndpointTypes []string `json:"supported_endpoint_types"`
}

type pricingCatalogResponse struct {
	Models []pricingModel `json:"models"`
}

type pricingModel struct {
	ModelName              string   `json:"model_name"`
	Type                   string   `json:"type"`
	Chat                   bool     `json:"chat"`
	Tags                   []string `json:"tags"`
	SupportedEndpointTypes []string `json:"supported_endpoint_types"`
	InputPrice             *float64 `json:"input_price"`
	OutputPrice            *float64 `json:"output_price"`
}

// modelsDevEffortCatalog is the minimal models.dev shape read for the
// cross-provider effort index. The unorouter provider's own metadata stays
// with the SDK's catalog source; this probe only reads reasoning options that
// other providers publish for the same model ID, because unorouter's entries
// in models.dev are few and never carry effort levels.
type modelsDevEffortCatalog map[string]modelsDevEffortProvider

type modelsDevEffortProvider struct {
	Models map[string]modelsDevEffortModel `json:"models"`
}

type modelsDevEffortModel struct {
	ReasoningOptions []modelsDevReasoningOption `json:"reasoning_options"`
}

type modelsDevReasoningOption struct {
	Type   string   `json:"type"`
	Values []string `json:"values"`
}

type overridesFile struct {
	Models map[string]modelOverride `json:"models"`
}

type modelOverride struct {
	Enabled          *bool     `json:"enabled,omitzero"`
	Name             *string   `json:"name,omitzero"`
	ContextWindow    *int      `json:"context_window,omitzero"`
	MaxOutputTokens  *int      `json:"max_output_tokens,omitzero"`
	ToolCall         *bool     `json:"tool_call,omitzero"`
	ImageInput       *bool     `json:"image_input,omitzero"`
	Reasoning        *bool     `json:"reasoning,omitzero"`
	ReasoningEfforts *[]string `json:"reasoning_efforts,omitzero"`
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	stackDir := os.Getenv("ACODE_STACK_DIR")
	if stackDir == "" {
		stackDir = "."
	}
	fs := flag.NewFlagSet("refresh-unorouter-models", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var opts options
	fs.StringVar(&opts.modelsURL, "models-url", defaultModelsURL, "unorouter OpenAI-compatible models endpoint")
	fs.StringVar(&opts.catalogURL, "catalog-url", defaultCatalogURL, "unorouter public pricing catalog endpoint")
	fs.StringVar(&opts.modelsDevURL, "models-dev-url", defaultModelsDevURL, "models.dev catalog URL used as a fallback (empty skips it)")
	fs.StringVar(&opts.overridesPath, "overrides", filepath.Join(stackDir, composeOverridePath), "JSON file with manual per-model overrides")
	fs.StringVar(&opts.litellmConfigPath, "litellm-config", filepath.Join(stackDir, composeConfigPath), "LiteLLM config file whose generated model_list block is replaced")
	fs.StringVar(&opts.acodeModelsPath, "acode-models", filepath.Join(stackDir, composeAcodeSeedPath), "acode provider models seed file to write")
	fs.StringVar(&opts.baseURL, "base-url", defaultBaseURL, "upstream unorouter API base URL written into every catalog entry")
	fs.DurationVar(&opts.timeout, "timeout", defaultTimeout, "timeout for each HTTP catalog request")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintln(stderr, "refresh-unorouter-models: unexpected positional arguments")
		return 2
	}
	opts.token = os.Getenv("UNO_API_KEY")
	summary, err := refresh(context.Background(), opts)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "refresh-unorouter-models: %v\n", err)
		return 1
	}
	for _, warning := range summary.warnings {
		_, _ = fmt.Fprintf(stderr, "refresh-unorouter-models: warning: %s\n", warning)
	}
	_, _ = fmt.Fprintf(stdout, "included %d models, skipped %d", summary.included, totalSkipped(summary.skipped))
	if detail := formatSkipped(summary.skipped); detail != "" {
		_, _ = fmt.Fprintf(stdout, " (%s)", detail)
	}
	_, _ = fmt.Fprintf(stdout, "; wrote %s and %s\n", opts.acodeModelsPath, opts.litellmConfigPath)
	return 0
}

func refresh(ctx context.Context, opts options) (buildSummary, error) {
	if strings.TrimSpace(opts.modelsURL) == "" {
		return buildSummary{}, errors.New("models URL is required")
	}
	if strings.TrimSpace(opts.catalogURL) == "" {
		return buildSummary{}, errors.New("pricing catalog URL is required")
	}
	if strings.TrimSpace(opts.litellmConfigPath) == "" || strings.TrimSpace(opts.acodeModelsPath) == "" {
		return buildSummary{}, errors.New("output paths are required")
	}
	client := &http.Client{Timeout: opts.timeout}
	summary, err := buildModels(ctx, client, opts)
	if err != nil {
		return buildSummary{}, err
	}
	existing, err := os.ReadFile(opts.litellmConfigPath)
	if err != nil {
		return buildSummary{}, fmt.Errorf("read %s: %w", opts.litellmConfigPath, err)
	}
	updated, err := replaceGeneratedBlock(existing, summary.litellmBlock)
	if err != nil {
		return buildSummary{}, fmt.Errorf("update %s: %w", opts.litellmConfigPath, err)
	}
	if err := writeFileAtomic(opts.acodeModelsPath, summary.seedJSON); err != nil {
		return buildSummary{}, err
	}
	if err := writeFileAtomic(opts.litellmConfigPath, updated); err != nil {
		return buildSummary{}, err
	}
	return summary, nil
}

func buildModels(ctx context.Context, client *http.Client, opts options) (buildSummary, error) {
	var summary buildSummary
	modelsResponse, err := fetchJSON[unorouterModelsResponse](ctx, client, opts.modelsURL, opts.token)
	if err != nil {
		return summary, err
	}
	if len(modelsResponse.Data) == 0 {
		return summary, fmt.Errorf("%s has no models", opts.modelsURL)
	}
	catalogResponse, err := fetchJSON[pricingCatalogResponse](ctx, client, opts.catalogURL, "")
	if err != nil {
		return summary, err
	}
	devModels, devEfforts := loadModelsDev(ctx, client, opts.modelsDevURL, opts.timeout, &summary.warnings)
	overrides, err := loadOverrides(opts.overridesPath)
	if err != nil {
		return summary, err
	}

	entries := make(map[string]unorouterModelEntry, len(modelsResponse.Data))
	for _, entry := range modelsResponse.Data {
		if entry.ID == "" {
			return summary, fmt.Errorf("%s returned a model with an empty id", opts.modelsURL)
		}
		if _, exists := entries[entry.ID]; exists {
			return summary, fmt.Errorf("%s returned duplicate model %q", opts.modelsURL, entry.ID)
		}
		entries[entry.ID] = entry
	}
	if err := validateOverrides(overrides, entries, opts.modelsURL); err != nil {
		return summary, err
	}
	pricing := make(map[string]pricingModel, len(catalogResponse.Models))
	for _, entry := range catalogResponse.Models {
		pricing[entry.ModelName] = entry
	}
	ids := make([]string, 0, len(entries))
	for id := range entries {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	for _, id := range ids {
		price, hasPrice := pricing[id]
		entry, ok, reason := buildModel(id, entries[id], price, hasPrice, devModels[id], derivedEfforts(devEfforts, id), overrides[id], opts.baseURL)
		if !ok {
			if reason != "" {
				if summary.skipped == nil {
					summary.skipped = make(map[string]int)
				}
				summary.skipped[reason]++
			}
			continue
		}
		summary.models = append(summary.models, entry)
	}
	if len(summary.models) == 0 {
		return summary, errors.New("no usable unorouter models")
	}
	summary.included = len(summary.models)
	summary.litellmBlock = renderLiteLLMBlock(summary.models, opts.baseURL)
	summary.seedJSON, err = renderSeed(summary.models)
	if err != nil {
		return summary, err
	}
	return summary, nil
}

// loadModelsDev reads models.dev for two independent pieces of metadata: the
// unorouter provider entry through the SDK's catalog source, normalized like
// acode, and a cross-provider effort index for the same model IDs. Any failure
// or absent provider is a warning, never a hard refresh failure.
func loadModelsDev(ctx context.Context, client *http.Client, rawURL string, timeout time.Duration, warnings *[]string) (map[string]model.CatalogModel, map[string][]string) {
	if strings.TrimSpace(rawURL) == "" {
		return nil, nil
	}
	if err := model.ValidateCatalogURL(rawURL); err != nil {
		*warnings = append(*warnings, fmt.Sprintf("models.dev fallback unavailable: %v", err))
		return nil, nil
	}
	fallback, fallbackWarning := loadModelsDevFallback(ctx, rawURL, timeout)
	if fallbackWarning != "" {
		*warnings = append(*warnings, fallbackWarning)
	}
	catalog, err := fetchJSON[modelsDevEffortCatalog](ctx, client, rawURL, "")
	if err != nil {
		// The SDK fallback already reported the same unreachable catalog.
		if fallbackWarning == "" {
			*warnings = append(*warnings, fmt.Sprintf("models.dev effort lookup unavailable: %v", err))
		}
		return fallback, nil
	}
	return fallback, indexModelsDevEfforts(catalog)
}

// loadModelsDevFallback loads the unorouter provider from models.dev through the
// SDK's catalog source so the fallback uses the same normalization as acode.
// A non-empty return is the warning to report; it is never fatal.
func loadModelsDevFallback(ctx context.Context, rawURL string, timeout time.Duration) (map[string]model.CatalogModel, string) {
	dir, err := os.MkdirTemp("", "refresh-unorouter-models-")
	if err != nil {
		return nil, fmt.Sprintf("models.dev fallback unavailable: %v", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	source, err := model.NewModelsDevSource(model.CatalogOptions{
		URL:       rawURL,
		StateDir:  dir,
		UserAgent: "acode-refresh-unorouter-models",
		TTL:       model.CatalogTTL,
		Timeout:   timeout,
	})
	if err != nil {
		return nil, fmt.Sprintf("models.dev fallback unavailable: %v", err)
	}
	catalog, err := source.Load(ctx, seedProvider)
	if err != nil {
		return nil, fmt.Sprintf("models.dev fallback unavailable: %v", err)
	}
	if len(catalog.Models) == 0 {
		return nil, "models.dev fallback returned no unorouter models"
	}
	return catalog.Models, ""
}

// indexModelsDevEfforts picks one effort list per model ID from every
// models.dev provider that publishes it. The most common list wins; a tie
// prefers the shorter list, then the lexicographically smaller one, so the
// result is deterministic and biased towards fewer advertised levels. A
// single provider's list is accepted because models.dev records model
// capabilities per model, not per routing provider.
func indexModelsDevEfforts(catalog modelsDevEffortCatalog) map[string][]string {
	type tally struct {
		counts map[string]int
		lists  map[string][]string
	}
	byID := make(map[string]*tally)
	for _, provider := range catalog {
		for id, raw := range provider.Models {
			efforts := effortValues(raw.ReasoningOptions)
			if len(efforts) == 0 {
				continue
			}
			key := strings.Join(efforts, ",")
			entry := byID[id]
			if entry == nil {
				entry = &tally{counts: make(map[string]int), lists: make(map[string][]string)}
				byID[id] = entry
			}
			entry.counts[key]++
			entry.lists[key] = efforts
		}
	}
	index := make(map[string][]string, len(byID))
	for id, entry := range byID {
		bestKey := ""
		bestCount := 0
		for key, count := range entry.counts {
			switch {
			case count > bestCount:
				bestKey, bestCount = key, count
			case count == bestCount && betterEffortList(key, bestKey):
				bestKey = key
			}
		}
		index[id] = append([]string(nil), entry.lists[bestKey]...)
	}
	return index
}

// betterEffortList reports whether candidate wins a count tie against current.
func betterEffortList(candidate, current string) bool {
	candidateValues := strings.Split(candidate, ",")
	currentValues := strings.Split(current, ",")
	if len(candidateValues) != len(currentValues) {
		return len(candidateValues) < len(currentValues)
	}
	return candidate < current
}

// effortValues extracts the validated, deduplicated effort values from one
// model's reasoning options. Values are sorted lexicographically only so the
// generated seed is deterministic; acode re-normalizes the list into the SDK's
// canonical order when it loads the seed.
func effortValues(options []modelsDevReasoningOption) []string {
	var values []string
	for _, option := range options {
		if option.Type != "effort" {
			continue
		}
		for _, value := range option.Values {
			value = strings.TrimSpace(value)
			if model.ValidReasoningEffort(value) {
				values = append(values, value)
			}
		}
	}
	values = normalizeEfforts(values)
	slices.Sort(values)
	if len(values) > model.MaxReasoningEfforts {
		values = values[:model.MaxReasoningEfforts]
	}
	return values
}

// derivedEfforts returns the cross-provider effort list for id, falling back
// from a :free alias to the base model ID.
func derivedEfforts(index map[string][]string, id string) []string {
	if len(index) == 0 {
		return nil
	}
	if efforts, ok := index[id]; ok {
		return efforts
	}
	if base, ok := strings.CutSuffix(id, ":free"); ok {
		return index[base]
	}
	return nil
}

// validateOverrides rejects bad override names or values up front so a typo
// fails the refresh instead of silently dropping a model.
func validateOverrides(overrides map[string]modelOverride, entries map[string]unorouterModelEntry, modelsURL string) error {
	ids := make([]string, 0, len(overrides))
	for id := range overrides {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if _, ok := entries[id]; !ok {
			return fmt.Errorf("override model %q is not in %s", id, modelsURL)
		}
		override := overrides[id]
		if override.ContextWindow != nil && *override.ContextWindow <= 0 {
			return fmt.Errorf("override model %q: context_window must be positive", id)
		}
		if override.MaxOutputTokens != nil && *override.MaxOutputTokens < 0 {
			return fmt.Errorf("override model %q: max_output_tokens must not be negative", id)
		}
		if override.Name != nil && strings.TrimSpace(*override.Name) == "" {
			return fmt.Errorf("override model %q: name must not be empty", id)
		}
		if override.ReasoningEfforts != nil {
			for _, effort := range *override.ReasoningEfforts {
				if !model.ValidReasoningEffort(strings.TrimSpace(effort)) {
					return fmt.Errorf("override model %q: invalid reasoning effort %q", id, effort)
				}
			}
		}
	}
	return nil
}

// buildModel merges unorouter's own endpoints, the pricing catalog, best-effort
// models.dev data (including cross-provider reasoning efforts), and operator
// overrides into one catalog entry. ok is false with a skip reason when the
// model should not be published.
func buildModel(id string, entry unorouterModelEntry, price pricingModel, hasPrice bool, dev model.CatalogModel, fallbackEfforts []string, override modelOverride, baseURL string) (model.CatalogModel, bool, string) {
	if override.Enabled != nil && !*override.Enabled {
		return model.CatalogModel{}, false, "disabled by override"
	}
	forceInclude := override.Enabled != nil && *override.Enabled
	if !hasPrice && !forceInclude {
		return model.CatalogModel{}, false, "not in unorouter pricing catalog"
	}
	if hasPrice {
		if price.Type != "" && price.Type != "text" {
			return model.CatalogModel{}, false, "not a chat text model"
		}
		if !price.Chat {
			return model.CatalogModel{}, false, "not a chat model"
		}
	}
	endpointTypes := entry.SupportedEndpointTypes
	if hasPrice && len(price.SupportedEndpointTypes) > 0 {
		endpointTypes = price.SupportedEndpointTypes
	}
	if len(endpointTypes) > 0 && !slices.Contains(endpointTypes, "openai") {
		return model.CatalogModel{}, false, "not OpenAI-compatible"
	}

	toolCall := hasTag(price.Tags, "Tools") || dev.ToolCall
	if override.ToolCall != nil {
		toolCall = *override.ToolCall
	}
	if !toolCall {
		return model.CatalogModel{}, false, "tool calls not advertised"
	}

	contextWindow := entry.ContextLength
	if contextWindow <= 0 {
		contextWindow = dev.ContextWindow
	}
	if override.ContextWindow != nil {
		contextWindow = *override.ContextWindow
	}
	if contextWindow <= 0 {
		return model.CatalogModel{}, false, "missing context window"
	}
	outputLimit := entry.MaxOutputTokens
	if outputLimit <= 0 {
		outputLimit = dev.OutputLimit
	}
	if override.MaxOutputTokens != nil {
		outputLimit = *override.MaxOutputTokens
	}
	if outputLimit > contextWindow {
		outputLimit = contextWindow
	}

	imageInput := hasTag(price.Tags, "Vision") || dev.ImageInput
	if override.ImageInput != nil {
		imageInput = *override.ImageInput
	}
	reasoning := hasTag(price.Tags, "Reasoning") || dev.Reasoning
	if override.Reasoning != nil {
		reasoning = *override.Reasoning
	}
	var efforts []string
	switch {
	case override.ReasoningEfforts != nil:
		efforts = append([]string(nil), (*override.ReasoningEfforts)...)
	case len(dev.ReasoningEfforts) > 0:
		efforts = append([]string(nil), dev.ReasoningEfforts...)
	case reasoning:
		efforts = append(efforts, fallbackEfforts...)
	}
	name := id
	if dev.Name != "" {
		name = dev.Name
	}
	if override.Name != nil {
		name = *override.Name
	}
	var cost *model.CatalogCost
	if hasPrice {
		cost = catalogCost(price)
	} else if dev.Cost != nil {
		cost = dev.Cost
	}
	return model.CatalogModel{
		ID:               id,
		Name:             name,
		Provider:         seedProvider,
		Dialect:          model.DialectChat,
		BaseURL:          baseURL,
		ContextWindow:    contextWindow,
		OutputLimit:      outputLimit,
		ToolCall:         true,
		ImageInput:       imageInput,
		Reasoning:        reasoning,
		ReasoningEfforts: normalizeEfforts(efforts),
		Cost:             cost,
	}, true, ""
}

func hasTag(tags []string, want string) bool {
	return slices.Contains(tags, want)
}

func catalogCost(price pricingModel) *model.CatalogCost {
	if price.InputPrice == nil || price.OutputPrice == nil {
		return nil
	}
	input, ok := microUSD(*price.InputPrice)
	if !ok {
		return nil
	}
	output, ok := microUSD(*price.OutputPrice)
	if !ok {
		return nil
	}
	return &model.CatalogCost{InputMicroUSD: input, OutputMicroUSD: output}
}

func microUSD(dollarsPerMillion float64) (int64, bool) {
	if math.IsNaN(dollarsPerMillion) || math.IsInf(dollarsPerMillion, 0) || dollarsPerMillion < 0 {
		return 0, false
	}
	value := math.Round(dollarsPerMillion * 1_000_000)
	if value > math.MaxInt64 {
		return 0, false
	}
	return int64(value), true
}

func normalizeEfforts(values []string) []string {
	var out []string
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func loadOverrides(path string) (map[string]modelOverride, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read overrides %s: %w", path, err)
	}
	var document overridesFile
	if err := jsonv2.Unmarshal(data, &document, jsonv2.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("overrides %s: %w", path, err)
	}
	if document.Models == nil {
		document.Models = map[string]modelOverride{}
	}
	return document.Models, nil
}

func fetchJSON[T any](ctx context.Context, client *http.Client, rawURL, token string) (T, error) {
	var zero T
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return zero, fmt.Errorf("build request %s: %w", rawURL, err)
	}
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return zero, fmt.Errorf("fetch %s: %w", rawURL, err)
	}
	// The body is read below; a close error cannot change the result.
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return zero, fmt.Errorf("fetch %s: status %d", rawURL, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return zero, fmt.Errorf("read %s: %w", rawURL, err)
	}
	if len(body) > maxResponseBytes {
		return zero, fmt.Errorf("read %s: response exceeds %d bytes", rawURL, maxResponseBytes)
	}
	var value T
	if err := jsonv2.Unmarshal(body, &value); err != nil {
		return zero, fmt.Errorf("decode %s: %w", rawURL, err)
	}
	return value, nil
}

func renderLiteLLMBlock(entries []model.CatalogModel, baseURL string) string {
	var b strings.Builder
	b.WriteString("model_list:\n")
	for _, entry := range entries {
		fmt.Fprintf(&b, "  - model_name: %s\n", yamlString(entry.ID))
		fmt.Fprintf(&b, "    litellm_params: {model: %s, api_base: %s, api_key: \"os.environ/UNO_API_KEY\"}\n",
			yamlString("openai/"+entry.ID), yamlString(baseURL))
		fmt.Fprintf(&b, "    model_info: {max_input_tokens: %d", entry.ContextWindow)
		if entry.OutputLimit > 0 {
			fmt.Fprintf(&b, ", max_output_tokens: %d", entry.OutputLimit)
		}
		fmt.Fprintf(&b, ", mode: chat, supports_function_calling: %t, supports_vision: %t, supports_reasoning: %t}\n",
			entry.ToolCall, entry.ImageInput, entry.Reasoning)
	}
	return b.String()
}

func yamlString(value string) string {
	encoded, err := jsonv2.Marshal(value)
	if err != nil {
		return `""`
	}
	return string(encoded)
}

func renderSeed(entries []model.CatalogModel) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("{\n")
	fmt.Fprintf(&b, "  \"version\": %d,\n", seedVersion)
	fmt.Fprintf(&b, "  \"provider\": %s,\n", yamlString(seedProvider))
	b.WriteString("  \"models\": {\n")
	for i, entry := range entries {
		key, err := jsonv2.Marshal(entry.ID)
		if err != nil {
			return nil, fmt.Errorf("marshal seed key %q: %w", entry.ID, err)
		}
		value, err := jsonv2.Marshal(entry)
		if err != nil {
			return nil, fmt.Errorf("marshal seed model %q: %w", entry.ID, err)
		}
		fmt.Fprintf(&b, "    %s: %s", key, value)
		if i < len(entries)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	b.WriteString("  }\n}\n")
	return b.Bytes(), nil
}

func replaceGeneratedBlock(config []byte, block string) ([]byte, error) {
	begin := bytes.Index(config, []byte(beginMarker))
	if begin < 0 {
		return nil, fmt.Errorf("missing %q marker", beginMarker)
	}
	end := bytes.Index(config, []byte(endMarker))
	if end < 0 {
		return nil, fmt.Errorf("missing %q marker", endMarker)
	}
	if end < begin {
		return nil, errors.New("end marker precedes begin marker")
	}
	out := make([]byte, 0, len(config)+len(block))
	out = append(out, config[:begin]...)
	out = append(out, beginMarker...)
	out = append(out, '\n')
	out = append(out, block...)
	out = append(out, config[end:]...)
	return out, nil
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create directory %s: %w", dir, err)
	}
	temp, err := os.CreateTemp(dir, ".refresh-unorouter-models-*")
	if err != nil {
		return fmt.Errorf("create temporary file in %s: %w", dir, err)
	}
	tempName := temp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = temp.Close()
			_ = os.Remove(tempName)
		}
	}()
	if _, err := temp.Write(data); err != nil {
		return fmt.Errorf("write %s: %w", tempName, err)
	}
	if err := temp.Chmod(0o644); err != nil {
		return fmt.Errorf("chmod %s: %w", tempName, err)
	}
	if err := temp.Sync(); err != nil {
		return fmt.Errorf("sync %s: %w", tempName, err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close %s: %w", tempName, err)
	}
	if err := os.Rename(tempName, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	cleanup = false
	return nil
}

func totalSkipped(skipped map[string]int) int {
	total := 0
	for _, count := range skipped {
		total += count
	}
	return total
}

func formatSkipped(skipped map[string]int) string {
	if len(skipped) == 0 {
		return ""
	}
	reasons := make([]string, 0, len(skipped))
	for reason := range skipped {
		reasons = append(reasons, reason)
	}
	slices.Sort(reasons)
	parts := make([]string, 0, len(reasons))
	for _, reason := range reasons {
		parts = append(parts, fmt.Sprintf("%s: %d", reason, skipped[reason]))
	}
	return strings.Join(parts, ", ")
}
