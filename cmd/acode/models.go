package main

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/eddiectc/acode/internal/tui"
	"github.com/eddiectc/aharness/agent"
	"github.com/eddiectc/aharness/model"
)

const (
	// exitProvider is the provider/transport failure exit code.
	exitProvider = 3
	// exitProtocol is the malformed provider/catalog response exit code.
	exitProtocol = 4
	// maxProviderModelsFileBytes caps the operator-supplied provider model
	// seed file. It matches the config-file cap.
	maxProviderModelsFileBytes = 1 << 20
)

// providerModelsFile is the JSON shape of an operator-supplied model seed for
// OpenAI /v1/models discovery. Every entry uses the SDK's catalog schema and
// replaces the models.dev seed for the selected provider.
type providerModelsFile struct {
	Version  int                           `json:"version"`
	Provider string                        `json:"provider"`
	Models   map[string]model.CatalogModel `json:"models"`
}

// newCatalogSource selects models.dev, metadata from LiteLLM's /model/info,
// or OpenAI-style ID discovery with a separate metadata seed. Only the two
// configured provider endpoints receive the provider token.
func newCatalogSource(cfg config) (model.CatalogSource, error) {
	if strings.TrimSpace(cfg.ProviderModelsURL) == "" {
		return model.NewModelsDevSource(model.CatalogOptions{
			URL:       cfg.ModelsDevURL,
			StateDir:  cfg.StateDir,
			UserAgent: acodeUserAgent(cfg.HarnessVersion),
			Timeout:   cfg.CatalogTimeout,
		})
	}
	if isLiteLLMModelInfoURL(cfg.ProviderModelsURL) {
		if cfg.ProviderModelsFile != "" {
			return nil, errors.New("ACODE_PROVIDER_MODELS_FILE is only supported with OpenAI-style model discovery")
		}
		return model.NewLiteLLMModelInfoSource(model.LiteLLMModelInfoOptions{
			URL:       cfg.ProviderModelsURL,
			StateDir:  cfg.StateDir,
			Token:     cfg.Token,
			UserAgent: acodeUserAgent(cfg.HarnessVersion),
			Timeout:   cfg.CatalogTimeout,
		})
	}
	seed, err := providerModelsSeed(cfg)
	if err != nil {
		return nil, err
	}
	return model.NewOpenAIModelsSource(model.OpenAIModelsOptions{
		URL:       cfg.ProviderModelsURL,
		StateDir:  cfg.StateDir,
		Token:     cfg.Token,
		UserAgent: acodeUserAgent(cfg.HarnessVersion),
		Now:       time.Now,
		TTL:       model.CatalogTTL,
		Timeout:   cfg.CatalogTimeout,
		Seed:      seed,
	})
}

// isLiteLLMModelInfoURL recognizes the model-info endpoint even when a
// reverse proxy adds a path prefix.
func isLiteLLMModelInfoURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/model/info")
}

// providerModelsSeed returns the metadata seed for OpenAI /v1/models
// discovery. An operator-supplied seed file replaces models.dev so discovery
// does not depend on the network or on models.dev's limited provider entries.
func providerModelsSeed(cfg config) (map[string]model.CatalogModel, error) {
	if cfg.ProviderModelsFile != "" {
		return loadProviderModelsFile(cfg.ProviderModelsFile, cfg.Provider)
	}
	return modelsDevSeed(cfg), nil
}

// loadProviderModelsFile reads and validates one operator-supplied model seed
// file. Unknown members, a wrong version or provider, or an ID mismatch are
// config errors because a typo must not silently mark models unavailable.
func loadProviderModelsFile(path, provider string) (map[string]model.CatalogModel, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read provider models file %s: %w", path, err)
	}
	// The seed file is read-only; a close error cannot change the result.
	defer func() { _ = file.Close() }()

	data, err := io.ReadAll(io.LimitReader(file, maxProviderModelsFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read provider models file %s: %w", path, err)
	}
	if len(data) > maxProviderModelsFileBytes {
		return nil, fmt.Errorf("provider models file %s exceeds %d bytes", path, maxProviderModelsFileBytes)
	}

	var document providerModelsFile
	if err := jsonv2.Unmarshal(data, &document, jsonv2.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("provider models file %s: %w", path, err)
	}
	if document.Version != 1 {
		return nil, fmt.Errorf("provider models file %s: unsupported version %d, want 1", path, document.Version)
	}
	if document.Provider != provider {
		return nil, fmt.Errorf("provider models file %s: provider %q does not match selected provider %q", path, document.Provider, provider)
	}
	if len(document.Models) == 0 {
		return nil, fmt.Errorf("provider models file %s: no models", path)
	}
	for id, entry := range document.Models {
		if entry.ID != id {
			return nil, fmt.Errorf("provider models file %s: model %q declares id %q", path, id, entry.ID)
		}
		if entry.Provider != "" && entry.Provider != provider {
			return nil, fmt.Errorf("provider models file %s: model %q declares provider %q", path, id, entry.Provider)
		}
		entry.Provider = provider
		if err := entry.Validate(); err != nil {
			return nil, fmt.Errorf("provider models file %s: model %q: %w", path, id, err)
		}
		if !entry.ToolCall {
			return nil, fmt.Errorf("provider models file %s: model %q: tool calls are not enabled", path, id)
		}
		document.Models[id] = entry
	}
	return document.Models, nil
}

// modelsDevSeed loads models.dev metadata for the provider as best-effort seed
// data. The seed never receives the provider token and never blocks discovery:
// on any error the provider endpoint remains the only source and missing
// metadata is reported as unavailable.
func modelsDevSeed(cfg config) map[string]model.CatalogModel {
	src, err := model.NewModelsDevSource(model.CatalogOptions{
		URL:       cfg.ModelsDevURL,
		StateDir:  cfg.StateDir,
		UserAgent: acodeUserAgent(cfg.HarnessVersion),
		Now:       time.Now,
		TTL:       model.CatalogTTL,
		Timeout:   cfg.CatalogTimeout,
	})
	if err != nil {
		return nil
	}
	cat, err := src.Load(context.Background(), cfg.Provider)
	if err != nil {
		return nil
	}
	if len(cat.Models) == 0 {
		return nil
	}
	return cat.Models
}

// catalogExitCode maps catalog failures to the documented exit codes.
func catalogExitCode(err error) int {
	switch {
	case errors.Is(err, model.ErrCatalogUnavailable):
		return exitProvider
	case errors.Is(err, model.ErrCatalogInvalid):
		return exitProtocol
	case errors.Is(err, model.ErrCatalogCache):
		return exitConfig
	default:
		return exitConfig
	}
}

// warnf writes one operator warning line. All discovered strings are
// sanitized before reaching a terminal.
func warnf(w io.Writer, format string, args ...any) {
	if w == nil {
		return
	}
	_, _ = fmt.Fprintf(w, "acode: warning: %s\n", catalogField(fmt.Sprintf(format, args...), 2048))
}

func warnCatalog(w io.Writer, cat model.Catalog) {
	for _, warning := range cat.Warnings {
		warnf(w, "%s", warning)
	}
}

// warnCatalogTo routes catalog warnings through a caller-supplied sink, such
// as the TUI notice stream.
func warnCatalogTo(warn func(string), cat model.Catalog) {
	if warn == nil {
		return
	}
	for _, warning := range cat.Warnings {
		warn(warning)
	}
}

// sessionCatalogSource constructs a source only when the caller explicitly
// changed the model; resume/fork without an explicit model stays offline.
func sessionCatalogSource(cfg config) (model.CatalogSource, error) {
	// An explicit non-default effort must be validated against the effective
	// model, even when the recorded model is unchanged. Explicit "default"
	// and plain resume/fork stay offline.
	explicitEffort := cfg.thinkingEffortSet && cfg.ThinkingEffort != ""
	if !cfg.modelSet && !explicitEffort {
		return nil, nil
	}
	return newCatalogSource(cfg)
}

// runCatalogAction performs the -refresh-models and -list-models terminal
// actions. It creates no session and reads no task.
func runCatalogAction(cfg config, stdout, stderr io.Writer) int {
	source, err := newCatalogSource(cfg)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "acode: %v\n", sanitizeText(err.Error()))
		return exitConfig
	}
	ctx := context.Background()
	var cat model.Catalog
	if cfg.RefreshModels {
		cat, err = source.Refresh(ctx, cfg.Provider)
	} else {
		cat, err = source.Revalidate(ctx, cfg.Provider)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "acode: %v\n", sanitizeText(err.Error()))
		return catalogExitCode(err)
	}
	warnCatalog(stderr, cat)
	usable := cat.Usable()
	if cfg.RefreshModels && !cfg.ListModels {
		writeRefreshSummary(stdout, cat, len(usable))
	}
	if cfg.ListModels {
		for _, m := range cat.SortedModels() {
			if err := m.Validate(); err != nil {
				warnf(stderr, "model %s: %v", m.ID, err)
			}
		}
		writeCatalogList(stdout, usable)
		if cfg.RefreshModels {
			writeRefreshSummary(stderr, cat, len(usable))
		}
	}
	return 0
}

func writeRefreshSummary(w io.Writer, cat model.Catalog, usable int) {
	_, _ = fmt.Fprintf(w, "refreshed %d usable models for %s from %s at %s\n",
		usable, catalogField(cat.Provider, 64), catalogField(cat.Source, 512),
		cat.FetchedAt.UTC().Format(time.RFC3339))
}

func writeCatalogList(w io.Writer, models []model.CatalogModel) {
	_, _ = fmt.Fprintln(w, "ID\tNAME\tDIALECT\tCONTEXT\tOUTPUT\tSTATUS\tEFFORT")
	for _, m := range models {
		output := "-"
		if m.OutputLimit > 0 {
			output = strconv.Itoa(m.OutputLimit)
		}
		status := m.Status
		if status == "" {
			status = "-"
		}
		effort := "-"
		if len(m.ReasoningEfforts) > 0 {
			effort = strings.Join(m.ReasoningEfforts, ",")
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\t%s\n",
			catalogField(m.ID, 256), catalogField(m.Name, 200), m.Dialect,
			m.ContextWindow, output, catalogField(status, 32), catalogField(effort, 256))
	}
}

// catalogField makes an untrusted catalog string safe for one tab-separated
// column: invalid UTF-8 and terminal controls are sanitized, and the value is
// capped without splitting a rune.
func catalogField(s string, limit int) string {
	s = tui.SanitizeLine(s)
	var b strings.Builder
	for _, r := range s {
		if b.Len()+utf8.RuneLen(r) > limit {
			break
		}
		_, _ = b.WriteRune(r)
	}
	return b.String()
}

// resolveNewModel loads the catalog and applies the selected model's dialect,
// base URL, context window, and optional input ceiling to a new session.
func resolveNewModel(ctx context.Context, cfg *config, source model.CatalogSource, stderr io.Writer) error {
	cat, err := source.Load(ctx, cfg.Provider)
	if err != nil {
		return err
	}
	warnCatalog(stderr, cat)
	m, err := usableCatalogModel(cat, cfg.Model)
	if err != nil {
		return err
	}
	if err := applyCatalogModel(cfg, m, func(w string) { warnf(stderr, "%s", w) }); err != nil {
		return err
	}
	cfg.Pricing = m.Pricing(cat.Source, cat.FetchedAt)
	if cfg.thinkingEffortSet && cfg.ThinkingEffort != "" {
		if err := validateModelThinkingEffort(cfg.ThinkingEffort, m); err != nil {
			return err
		}
	}
	if m.Deprecated {
		warnf(stderr, "model %s is deprecated", m.ID)
	}
	return validateEffective(cfg)
}

// validateModelThinkingEffort rejects an explicit effort the effective model
// does not advertise, with the model's advertised values in the message.
func validateModelThinkingEffort(value string, m model.CatalogModel) error {
	id := catalogField(m.ID, 256)
	if !m.Reasoning {
		return fmt.Errorf("thinking effort %q is not supported by model %q: the model does not support reasoning", value, id)
	}
	if m.SupportsEffort(value) {
		return nil
	}
	if len(m.ReasoningEfforts) == 0 {
		return fmt.Errorf("thinking effort %q is not supported by model %q: the model advertises no effort levels", value, id)
	}
	return fmt.Errorf("thinking effort %q is not supported by model %q; supported: %s",
		value, id, strings.Join(m.ReasoningEfforts, ", "))
}

// clearInheritedThinkingEffort applies the model-switch rule to the session
// configuration: an inherited effort the new model does not advertise is
// cleared with a visible warning.
func clearInheritedThinkingEffort(cfg *config, m model.CatalogModel, warn func(string)) {
	if cfg.ThinkingEffort == "" {
		return
	}
	cfg.ThinkingEffort = clearedThinkingEffort(cfg.ThinkingEffort, m, warn)
}

// clearedThinkingEffort returns value when m advertises it, or the provider
// default (the empty string) with a warning when it does not.
func clearedThinkingEffort(value string, m model.CatalogModel, warn func(string)) string {
	if value == "" {
		return ""
	}
	if m.SupportsEffort(value) {
		return value
	}
	reason := "does not advertise it"
	switch {
	case !m.Reasoning:
		reason = "does not support reasoning"
	case len(m.ReasoningEfforts) == 0:
		reason = "advertises no effort levels"
	}
	if warn != nil {
		warn(fmt.Sprintf("thinking effort %q cleared: model %s %s; using the provider default",
			value, catalogField(m.ID, 256), reason))
	}
	return ""
}

// usableCatalogModel looks up id and rejects entries the harness cannot use.
func usableCatalogModel(cat model.Catalog, id string) (model.CatalogModel, error) {
	m, err := cat.Lookup(id)
	if err != nil {
		return model.CatalogModel{}, err
	}
	if err := m.Validate(); err != nil {
		return model.CatalogModel{}, err
	}
	return m, nil
}

// routeModelBaseURL rewrites one catalog model base URL under the provider
// base URL override: the override's scheme, host, and path prefix replace the
// catalog route's while the model path survives, including any percent-escaped
// Gemini resource ID. A recorded route that already carries the override
// prefix has it stripped before reattachment, so a model switch or a gateway
// port change never doubles the prefix.
func routeModelBaseURL(modelBaseURL, providerBaseURL string) (string, error) {
	base, err := url.Parse(modelBaseURL)
	if err != nil {
		return "", fmt.Errorf("invalid model base URL %q: %w", modelBaseURL, err)
	}
	override, err := url.Parse(providerBaseURL)
	if err != nil {
		return "", fmt.Errorf("invalid provider base URL %q: %w", providerBaseURL, err)
	}
	prefix := strings.TrimRight(override.EscapedPath(), "/")
	path := base.EscapedPath()
	if prefix != "" && (path == prefix || strings.HasPrefix(path, prefix+"/")) {
		path = strings.TrimPrefix(path, prefix)
	}
	if path == "" {
		path = "/"
	} else if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	escaped := prefix + path
	unescaped, err := url.PathUnescape(escaped)
	if err != nil {
		return "", fmt.Errorf("join provider base URL %q: %w", providerBaseURL, err)
	}
	override.Path = unescaped
	override.RawPath = ""
	if override.EscapedPath() != escaped {
		override.RawPath = escaped
	}
	override.RawQuery = ""
	override.ForceQuery = false
	override.Fragment = ""
	return override.String(), nil
}

// applyCatalogModel applies one discovered model to the effective
// configuration. An explicit context flag is clamped to the model window and
// remains the value used when the TUI switches models again.
func applyCatalogModel(cfg *config, m model.CatalogModel, warn func(string)) error {
	if err := model.ValidateBaseURL(m.BaseURL); err != nil {
		return fmt.Errorf("model %q has no usable provider base URL: %w", m.ID, err)
	}
	cfg.Model = m.ID
	cfg.Dialect = m.Dialect
	if cfg.ProviderBaseURL == "" {
		cfg.BaseURL = m.BaseURL
	} else {
		routed, err := routeModelBaseURL(m.BaseURL, cfg.ProviderBaseURL)
		if err != nil {
			return fmt.Errorf("model %q: %w", m.ID, err)
		}
		cfg.BaseURL = routed
	}
	contextWindow := m.ContextWindow
	if cfg.maxContextSet && cfg.maxContextValue < contextWindow {
		contextWindow = cfg.maxContextValue
	} else if cfg.maxContextSet && cfg.maxContextValue > m.ContextWindow && warn != nil {
		warn(fmt.Sprintf("max context tokens %d clamped to the %s model context %d",
			cfg.maxContextValue, m.ID, m.ContextWindow))
	}
	cfg.MaxContextTokens = contextWindow
	cfg.InputLimit = m.InputLimit
	// A discovered model has a definite capability, so a text-only one makes
	// read_image fail fast instead of reading the file.
	cfg.ImageInput = boolPtr(m.ImageInput)
	return nil
}

// boolPtr returns a pointer to v. It expresses "capability known" for the
// tri-state fields where nil means unknown.
func boolPtr(v bool) *bool { return &v }

// resolveSessionThinkingEffort applies the resume/fork precedence: the
// explicit setting wins, otherwise the latest recorded value is inherited.
// Only an explicit non-default value requires a catalog fetch when the model
// is unchanged; an explicit model change already loaded it.
func resolveSessionThinkingEffort(ctx context.Context, cfg *config, state agent.State, source model.CatalogSource, resolved *model.CatalogModel, warn func(string)) error {
	if cfg.thinkingEffortSet {
		if cfg.ThinkingEffort == "" {
			// Explicit "default": clear any recorded value without a fetch.
			return nil
		}
		if resolved == nil {
			if source == nil {
				return errors.New("model catalog is required to set a thinking effort")
			}
			loaded, err := source.Load(ctx, cfg.Provider)
			if err != nil {
				return err
			}
			warnCatalogTo(warn, loaded)
			m, err := usableCatalogModel(loaded, cfg.Model)
			if err != nil {
				return err
			}
			cfg.Pricing = m.Pricing(loaded.Source, loaded.FetchedAt)
			resolved = &m
		}
		return validateModelThinkingEffort(cfg.ThinkingEffort, *resolved)
	}
	cfg.ThinkingEffort = state.ThinkingEffort
	if resolved != nil {
		clearInheritedThinkingEffort(cfg, *resolved, warn)
	}
	return nil
}

// applySessionDefaults inherits model, workspace, base URL, and limits from
// the durable session for resume and fork. Explicit values win. An explicit
// model change is resolved through the catalog; otherwise the catalog is not
// consulted and the recorded replay values are authoritative.
func applySessionDefaults(ctx context.Context, cfg *config, state agent.State, source model.CatalogSource, warn func(string)) error {
	if warn == nil {
		warn = func(string) {}
	}
	if !isSupportedProvider(state.Provider) {
		return fmt.Errorf("session provider %q is not supported; supported providers: %s", state.Provider, strings.Join(supportedProviders, ", "))
	}
	if cfg.providerSet && cfg.Provider != state.Provider {
		return fmt.Errorf("provider %q does not match the session provider %q", cfg.Provider, state.Provider)
	}
	cfg.Provider = state.Provider
	if !agent.SupportsPrompt(state.PromptVersion) {
		return fmt.Errorf("session prompt version %q is not supported by this binary", state.PromptVersion)
	}
	if !agent.SupportsToolset(state.ToolsetVersion) {
		return fmt.Errorf("session toolset version %q is not supported by this binary", state.ToolsetVersion)
	}
	var (
		cat      model.Catalog
		resolved *model.CatalogModel
	)
	if cfg.modelSet {
		if source == nil {
			return errors.New("model catalog is required to change the session model")
		}
		var err error
		cat, err = source.Load(ctx, cfg.Provider)
		if err != nil {
			return err
		}
		warnCatalogTo(warn, cat)
		m, err := usableCatalogModel(cat, cfg.Model)
		if err != nil {
			return err
		}
		if err := applyCatalogModel(cfg, m, warn); err != nil {
			return err
		}
		cfg.Pricing = m.Pricing(cat.Source, cat.FetchedAt)
		resolved = &m
		if m.Deprecated {
			warn(fmt.Sprintf("model %s is deprecated", m.ID))
		}
	} else {
		cfg.Pricing = state.Pricing
		cfg.Model = state.Model
		if cfg.Model == "" {
			cfg.Model = state.InitialModel
		}
		if cfg.Model == "" {
			return errors.New("session does not record a model; set -model")
		}
		cfg.Dialect = model.Dialect(state.Dialect)
		if cfg.Dialect == "" {
			cfg.Dialect = model.Dialect(state.InitialDialect)
		}
		if !supportedDialect(cfg.Dialect) {
			return fmt.Errorf("session records unsupported dialect %q; set -model", cfg.Dialect)
		}
		recordedContext := state.Limits.MaxContextTokens
		if recordedContext <= 0 {
			return errors.New("session does not record a context limit; set -model to resolve one")
		}
		contextWindow := recordedContext
		if cfg.maxContextSet {
			switch {
			case cfg.maxContextValue < contextWindow:
				contextWindow = cfg.maxContextValue
			case cfg.maxContextValue > contextWindow:
				warn(fmt.Sprintf("max context tokens %d clamped to the recorded session context %d",
					cfg.maxContextValue, recordedContext))
			}
		}
		cfg.MaxContextTokens = contextWindow
		// The recorded input cap already includes the old safety margin; the
		// effective cap is the smaller of it and the new margin-adjusted
		// context window.
		cfg.InputLimit = state.Limits.MaxInputTokens
		// The recorded contract has no image bit, so an inherited model stays
		// unknown and read_image lets the provider decide.
		cfg.ImageInput = nil
	}
	if err := resolveSessionThinkingEffort(ctx, cfg, state, source, resolved, warn); err != nil {
		return err
	}
	if !cfg.workspaceSet {
		cfg.Workspace = state.Workspace
	}
	if cfg.Workspace == "" {
		return errors.New("session does not record a workspace; set -workspace")
	}
	if cfg.BaseURL == "" {
		if state.BaseURL != "" {
			cfg.BaseURL = state.BaseURL
		} else {
			cfg.BaseURL = model.DefaultBaseURL
		}
	}
	if err := validateBaseURL(cfg.BaseURL); err != nil {
		return err
	}
	if cfg.ProviderBaseURL != "" {
		routed, err := routeModelBaseURL(cfg.BaseURL, cfg.ProviderBaseURL)
		if err != nil {
			return err
		}
		cfg.BaseURL = routed
	}
	if err := validateBaseURL(cfg.BaseURL); err != nil {
		return err
	}
	// Recorded run budgets are historical metadata. Only explicit flags
	// configure the new run; an omitted flag means unlimited.
	// An unset output flag inherits the recorded budget, including 0 (no
	// harness cap). An explicit 0 clears an inherited budget.
	if !cfg.maxOutputSet {
		cfg.MaxOutputTokens = state.Limits.MaxOutputTokens
	}
	cfg.PromptVersion = state.PromptVersion
	cfg.ToolsetVersion = state.ToolsetVersion
	// The recorded prompt, agent, grant, and host provenance are replay
	// values the engine host owns: a resumed or forked session keeps exactly
	// what it recorded, so an edited agent file never rewrites an existing
	// prompt and a pre-change session cannot delegate.
	cfg.Agent = state.Agent
	return validateEffective(cfg)
}

// baseURLIsLoopback reports whether a resolved base URL points at a local
// test server, where a missing provider token is expected.
func baseURLIsLoopback(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
