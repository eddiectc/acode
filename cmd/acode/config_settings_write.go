package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/eddiectc/acode/internal/render"
	"github.com/eddiectc/acode/internal/tui"
	"github.com/eddiectc/aharness/model"
	"github.com/eddiectc/aharness/tools"
)

// SetSetting persists one config-file key. The file is re-read and validated
// as a whole before the atomic replacement, so an external edit or a malformed
// file is never overwritten. Only the display preferences apply to this
// process; every other key is used at the next startup.
func (h *tuiHost) SetSetting(key, value string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	trimmed := strings.TrimSpace(value)
	var liveBool bool
	if key == tui.SettingRich || key == tui.SettingExpandAll {
		parsed, err := strconv.ParseBool(trimmed)
		if err != nil {
			return fmt.Errorf("%s must be true or false", key)
		}
		liveBool = parsed
	}
	liveTheme := tui.ThemeDefault
	if key == tui.SettingTheme {
		if trimmed != "" {
			parsed, err := tui.ParseTheme(trimmed)
			if err != nil {
				return err
			}
			liveTheme = parsed
		}
	}
	changed, err := h.updateConfigFile(func(file *fileConfig) (bool, error) {
		if err := h.applyConfigSetting(file, key, trimmed); err != nil {
			return false, err
		}
		return true, nil
	})
	if err != nil || !changed {
		return err
	}
	switch key {
	case tui.SettingRich:
		h.cfg.UIRich = liveBool
	case tui.SettingExpandAll:
		h.cfg.UIExpandAll = liveBool
	case tui.SettingTheme:
		h.cfg.UITheme = string(liveTheme)
	}
	return nil
}

// ResetSetting removes one saved key so the built-in default applies again. A
// key that is not in the file is a no-op and writes nothing.
func (h *tuiHost) ResetSetting(key string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	changed, err := h.updateConfigFile(func(file *fileConfig) (bool, error) {
		return clearConfigSetting(h.cfg, file, key)
	})
	if err != nil || !changed {
		return err
	}
	switch key {
	case tui.SettingRich:
		h.cfg.UIRich = true
	case tui.SettingExpandAll:
		h.cfg.UIExpandAll = false
	case tui.SettingTheme:
		h.cfg.UITheme = string(tui.ThemeDefault)
	}
	return nil
}

// updateConfigFile re-reads the active file, applies mutate, validates the
// result, and replaces the file atomically. It reports whether mutate changed
// anything; a no-op does not rewrite the file. The caller holds h.mu.
func (h *tuiHost) updateConfigFile(mutate func(*fileConfig) (bool, error)) (bool, error) {
	path := h.cfg.ConfigPath
	if path == "" {
		return false, errors.New(`the config file is disabled (-config ""); settings cannot be saved`)
	}
	if withinWorkspace(h.workspaceRoot(), path) {
		return false, errors.New("the config file is inside the workspace; settings are operator state and are never written there")
	}
	file, err := loadFileConfig(path, false)
	if err != nil {
		return false, err
	}
	changed, err := mutate(&file)
	if err != nil {
		return false, err
	}
	if !changed {
		return false, nil
	}
	if err := file.validate(path); err != nil {
		return false, err
	}
	if err := writeFileConfig(path, file); err != nil {
		return false, err
	}
	return true, nil
}

// applyConfigSetting parses and validates one value, then stores it in file. An
// empty string removes the key for every string-like kind. A secret value is
// never included in an error message.
func (h *tuiHost) applyConfigSetting(file *fileConfig, key, value string) error {
	value = strings.TrimSpace(value)
	switch key {
	case "model":
		if value == "" {
			file.Model = nil
			return nil
		}
		if len(value) > maxConfigModelBytes {
			return fmt.Errorf("model: %d bytes exceeds the %d-byte limit", len(value), maxConfigModelBytes)
		}
		if strings.ContainsFunc(value, unicode.IsSpace) || strings.ContainsFunc(value, unicode.IsControl) {
			return errors.New("model must not contain whitespace or control characters")
		}
		if len(h.catalog.Models) > 0 && value != h.next.model {
			m, ok := h.catalog.Models[value]
			if !ok {
				return fmt.Errorf("model %q is not in the loaded catalog", value)
			}
			if err := m.Validate(); err != nil {
				return fmt.Errorf("model %q: %w", value, err)
			}
		}
		file.Model = &value
	case "provider":
		if value == "" {
			file.Provider = nil
			return nil
		}
		if err := validateProvider(value); err != nil {
			return err
		}
		file.Provider = &value
	case "workspace":
		if value == "" {
			file.Workspace = nil
			return nil
		}
		dir, err := resolveWorkspace(value)
		if err != nil {
			return err
		}
		file.Workspace = &dir
	case "provider_base_url":
		if value == "" {
			file.ProviderBaseURL = nil
			return nil
		}
		if err := validateBaseURL(value); err != nil {
			return err
		}
		file.ProviderBaseURL = &value
	case "models_dev_url":
		if value == "" {
			file.ModelsDevURL = nil
			return nil
		}
		if err := model.ValidateCatalogURL(value); err != nil {
			return err
		}
		file.ModelsDevURL = &value
	case "provider_models_url":
		if value == "" {
			file.ProviderModelsURL = nil
			return nil
		}
		if err := validateBaseURL(value); err != nil {
			return fmt.Errorf("provider_models_url: %w", err)
		}
		file.ProviderModelsURL = &value
	case "searxng_url":
		if value == "" {
			file.SearXNGURL = nil
			return nil
		}
		normalized, err := tools.ParseSearXNGURL(value)
		if err != nil {
			return fmt.Errorf("searxng_url: %w", err)
		}
		file.SearXNGURL = &normalized
	case "web_timeout":
		if value == "" {
			file.WebTimeout = nil
			return nil
		}
		duration, err := parseSettingDuration(key, value)
		if err != nil {
			return err
		}
		if err := validateWebTimeout(duration); err != nil {
			return fmt.Errorf("web_timeout: %w", err)
		}
		converted := configDuration(duration)
		file.WebTimeout = &converted
	case "web_fetch_provider":
		if value == "" {
			// Clearing can only move the provider to the permissive builtin
			// default, so it is never gated; ResetSetting clears the same way.
			file.WebFetchProvider = nil
			return nil
		}
		provider, err := tools.ParseWebFetchProvider(value)
		if err != nil {
			return err
		}
		file.WebFetchProvider = &provider
		return validateWebFetchPairForWrite(h.cfg, *file, key)
	case "web_fetch_url":
		if value == "" {
			file.WebFetchURL = nil
			return nil
		}
		normalized, err := tools.ParseWebFetchURL(value)
		if err != nil {
			return err
		}
		file.WebFetchURL = &normalized
	case "web_fetch_key":
		if value == "" {
			file.WebFetchKey = nil
			return nil
		}
		if err := tools.ValidateWebFetchKey(value); err != nil {
			return fmt.Errorf("web_fetch_key: %w", err)
		}
		file.WebFetchKey = &value
	case "web_allowed_origins":
		origins, err := parseWebOriginList(value)
		if err != nil {
			return fmt.Errorf("web_allowed_origins: %w", err)
		}
		if len(origins) == 0 {
			// An empty list cannot make either pair invalid.
			file.WebAllowedOrigins = nil
			return nil
		}
		file.WebAllowedOrigins = &origins
		if err := validateWebFetchPairForWrite(h.cfg, *file, key); err != nil {
			return err
		}
		return validateWebRenderPairForWrite(h.cfg, *file, key)
	case "web_render_url":
		if value == "" {
			file.WebRenderURL = nil
			return validateWebRenderPairForWrite(h.cfg, *file, key)
		}
		normalized, err := render.ValidateEndpointURL(value)
		if err != nil {
			return fmt.Errorf("web_render_url: %w", err)
		}
		file.WebRenderURL = &normalized
		return validateWebRenderPairForWrite(h.cfg, *file, key)
	case "web_render_key":
		if value == "" {
			// Removing a key cannot leave a pair invalid, so it is never gated;
			// ResetSetting clears the same way.
			file.WebRenderKey = nil
			return nil
		}
		if err := render.ValidateKey(value); err != nil {
			return fmt.Errorf("web_render_key: %w", err)
		}
		file.WebRenderKey = &value
		return validateWebRenderPairForWrite(h.cfg, *file, key)
	case "web_render_timeout":
		if value == "" {
			file.WebRenderTimeout = nil
			return nil
		}
		duration, err := parseSettingDuration(key, value)
		if err != nil {
			return err
		}
		if err := validateWebRenderTimeout(duration); err != nil {
			return fmt.Errorf("web_render_timeout: %w", err)
		}
		converted := configDuration(duration)
		file.WebRenderTimeout = &converted
	case "image_generation_url":
		if value == "" {
			file.ImageGenerationURL = nil
			return nil
		}
		normalized, err := tools.ParseImageGenerationEndpoint(value)
		if err != nil {
			return fmt.Errorf("image_generation_url: %w", err)
		}
		file.ImageGenerationURL = &normalized
		return validateImageGenerationForWrite(h.cfg, *file, key)
	case "image_generation_model":
		if value == "" {
			file.ImageGenerationModel = nil
			return nil
		}
		file.ImageGenerationModel = &value
		return validateImageGenerationForWrite(h.cfg, *file, key)
	case "image_generation_key":
		if value == "" {
			// Removing a key cannot make a provider invalid, so it is never gated;
			// ResetSetting clears the same way.
			file.ImageGenerationKey = nil
			return nil
		}
		file.ImageGenerationKey = &value
		return validateImageGenerationForWrite(h.cfg, *file, key)
	case "image_generation_timeout":
		if value == "" {
			file.ImageGenerationTimeout = nil
			return nil
		}
		duration, err := parseSettingDuration(key, value)
		if err != nil {
			return err
		}
		if err := validateImageGenerationTimeout(duration); err != nil {
			return fmt.Errorf("image_generation_timeout: %w", err)
		}
		converted := configDuration(duration)
		file.ImageGenerationTimeout = &converted
	case "model_generation_url":
		if value == "" {
			file.ModelGenerationURL = nil
			return nil
		}
		normalized, err := tools.ParseModelGenerationEndpoint(value)
		if err != nil {
			return fmt.Errorf("model_generation_url: %w", err)
		}
		file.ModelGenerationURL = &normalized
		return validateModelGenerationForWrite(h.cfg, *file, key)
	case "model_generation_model":
		if value == "" {
			file.ModelGenerationModel = nil
			return nil
		}
		file.ModelGenerationModel = &value
		return validateModelGenerationForWrite(h.cfg, *file, key)
	case "model_generation_key":
		if value == "" {
			// Removing a key cannot make a provider invalid, so it is never gated;
			// ResetSetting clears the same way.
			file.ModelGenerationKey = nil
			return nil
		}
		file.ModelGenerationKey = &value
		return validateModelGenerationForWrite(h.cfg, *file, key)
	case "model_generation_timeout":
		if value == "" {
			file.ModelGenerationTimeout = nil
			return nil
		}
		duration, err := parseSettingDuration(key, value)
		if err != nil {
			return err
		}
		if err := validateModelGenerationTimeout(duration); err != nil {
			return fmt.Errorf("model_generation_timeout: %w", err)
		}
		converted := configDuration(duration)
		file.ModelGenerationTimeout = &converted
	case "thinking_effort":
		if value == "" || strings.EqualFold(value, "default") {
			file.ThinkingEffort = nil
			return nil
		}
		if !model.ValidReasoningEffort(value) {
			return fmt.Errorf("invalid thinking effort %q: must match [a-z][a-z0-9_-]* and be at most %d bytes",
				value, model.MaxThinkingEffortBytes)
		}
		modelID := h.next.model
		if file.Model != nil {
			modelID = *file.Model
		}
		if m, ok := h.catalog.Models[modelID]; ok {
			if err := validateModelThinkingEffort(value, m); err != nil {
				return err
			}
		}
		file.ThinkingEffort = &value
	case "max_turns", "max_total_tokens", "max_subagents", "max_context_tokens", "max_output_tokens":
		if value == "" {
			clearConfigInt(file, key)
			return nil
		}
		number, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("%s must be an integer", key)
		}
		if key == "max_context_tokens" {
			if number <= 0 {
				return fmt.Errorf("%s must be positive, got %d", key, number)
			}
		} else if number < 0 {
			return fmt.Errorf("%s must not be negative, got %d", key, number)
		}
		setConfigInt(file, key, number)
	case "session_timeout", "model_timeout", "http_timeout", "catalog_timeout":
		if value == "" {
			clearConfigDuration(file, key)
			return nil
		}
		duration, err := parseSettingDuration(key, value)
		if err != nil {
			return err
		}
		if (key == "http_timeout" || key == "catalog_timeout") && duration <= 0 {
			return fmt.Errorf("%s must be positive, got %s", key, duration)
		}
		if duration < 0 {
			return fmt.Errorf("%s must not be negative, got %s", key, duration)
		}
		setConfigDuration(file, key, duration)
	case "require_usage", "log_requests", "ui_rich", "ui_expand_all":
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("%s must be true or false", key)
		}
		setConfigBool(file, key, enabled)
	case "ui_theme":
		if value == "" {
			file.UITheme = nil
			return nil
		}
		theme, err := tui.ParseTheme(value)
		if err != nil {
			return fmt.Errorf("ui_theme: %w", err)
		}
		canonical := string(theme)
		file.UITheme = &canonical
	case "agent_overrides":
		return errors.New("agent_overrides is edited in /agents")
	default:
		return fmt.Errorf("unknown config setting %q", key)
	}
	return nil
}

// fileWebFetchProvider returns the provider the config file itself names,
// falling back to the built-in default.
func fileWebFetchProvider(file fileConfig) string {
	if file.WebFetchProvider != nil {
		return *file.WebFetchProvider
	}
	return tools.WebFetchProviderBuiltin
}

// fileWebAllowedOrigins returns the origin list the config file itself names.
func fileWebAllowedOrigins(file fileConfig) []string {
	if file.WebAllowedOrigins == nil {
		return nil
	}
	return *file.WebAllowedOrigins
}

// validateWebFetchPairForWrite rejects a provider/origin pair that would fail
// either as a standalone file or at the next startup. The file must stay
// self-consistent, and a higher flag or environment layer that wins at the next
// startup can still make the effective pair unusable, so both are checked.
func validateWebFetchPairForWrite(cfg config, file fileConfig, key string) error {
	if err := tools.ValidateWebFetchAllowedOrigins(fileWebFetchProvider(file), fileWebAllowedOrigins(file)); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	if err := tools.ValidateWebFetchAllowedOrigins(prospectiveWebFetchProvider(cfg, file), prospectiveWebAllowedOrigins(cfg, file)); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	return nil
}

// validateWebRenderPairForWrite rejects a web_render configuration the next
// startup would refuse: a key without an endpoint. Both the file alone and the
// effective mix are checked. An endpoint without an allowed origin is accepted
// here as it is at startup; the tool then denies every target.
func validateWebRenderPairForWrite(cfg config, file fileConfig, key string) error {
	if err := webRenderPairError(fileWebRenderURL(file), fileWebRenderKey(file)); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	if err := webRenderPairError(prospectiveWebRenderURL(cfg, file), prospectiveWebRenderKey(cfg, file)); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	return nil
}

// fileWebRenderURL returns the web_render URL the file itself names.
func fileWebRenderURL(file fileConfig) string {
	if file.WebRenderURL == nil {
		return ""
	}
	return *file.WebRenderURL
}

// fileWebRenderKey returns the web_render key the file itself names.
func fileWebRenderKey(file fileConfig) string {
	if file.WebRenderKey == nil {
		return ""
	}
	return *file.WebRenderKey
}

// webRenderPairError applies the cross-field rule to one resolved set.
func webRenderPairError(url, key string) error {
	if url == "" && key != "" {
		return errors.New("web_render_key requires web_render_url")
	}
	return nil
}

// validateImageGenerationForWrite rejects a complete image generation provider
// the next startup would refuse for an invalid model or key. A partial provider
// passes so the URL and the model can be entered in either order; the settings
// view warns about it and startup reports it as a config error. Both the file
// alone and the effective mix are checked.
func validateImageGenerationForWrite(cfg config, file fileConfig, key string) error {
	if err := imageGenerationProviderError(fileImageGenerationProvider(file)); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	if err := imageGenerationProviderError(prospectiveImageGeneration(cfg, file)); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	return nil
}

// fileImageGenerationProvider returns the provider triple the file itself
// names.
func fileImageGenerationProvider(file fileConfig) (url, key, model string) {
	if file.ImageGenerationURL != nil {
		url = *file.ImageGenerationURL
	}
	if file.ImageGenerationKey != nil {
		key = *file.ImageGenerationKey
	}
	if file.ImageGenerationModel != nil {
		model = *file.ImageGenerationModel
	}
	return url, key, model
}

// imageGenerationProviderError validates one resolved provider triple. An
// incomplete triple is allowed here because startup reports it as a config
// error and a partial provider must be enterable one field at a time.
func imageGenerationProviderError(url, key, model string) error {
	if url == "" || model == "" {
		return nil
	}
	return tools.ValidateImageGenerationConfig(url, key, model)
}

// validateModelGenerationForWrite rejects a complete model generation provider
// the next startup would refuse for an invalid model or key. A partial provider
// passes so the URL and the model can be entered in either order; the settings
// view warns about it and startup reports it as a config error. Both the file
// alone and the effective mix are checked.
func validateModelGenerationForWrite(cfg config, file fileConfig, key string) error {
	if err := modelGenerationProviderError(fileModelGenerationProvider(file)); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	if err := modelGenerationProviderError(prospectiveModelGeneration(cfg, file)); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	return nil
}

// fileModelGenerationProvider returns the provider triple the file itself
// names.
func fileModelGenerationProvider(file fileConfig) (url, key, model string) {
	if file.ModelGenerationURL != nil {
		url = *file.ModelGenerationURL
	}
	if file.ModelGenerationKey != nil {
		key = *file.ModelGenerationKey
	}
	if file.ModelGenerationModel != nil {
		model = *file.ModelGenerationModel
	}
	return url, key, model
}

// modelGenerationProviderError validates one resolved provider triple. An
// incomplete triple is allowed here because startup reports it as a config
// error and a partial provider must be enterable one field at a time.
func modelGenerationProviderError(url, key, model string) error {
	if url == "" || model == "" {
		return nil
	}
	return tools.ValidateModelGenerationConfig(url, key, model)
}

// parseSettingDuration parses an optional duration; an empty value is zero.
func parseSettingDuration(key, value string) (time.Duration, error) {
	if value == "" {
		return 0, nil
	}
	duration, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	return duration, nil
}

func clearConfigInt(file *fileConfig, key string) {
	switch key {
	case "max_turns":
		file.MaxTurns = nil
	case "max_total_tokens":
		file.MaxTotalTokens = nil
	case "max_subagents":
		file.MaxSubagents = nil
	case "max_context_tokens":
		file.MaxContextTokens = nil
	case "max_output_tokens":
		file.MaxOutputTokens = nil
	}
}

func setConfigInt(file *fileConfig, key string, value int) {
	switch key {
	case "max_turns":
		file.MaxTurns = &value
	case "max_total_tokens":
		file.MaxTotalTokens = &value
	case "max_subagents":
		file.MaxSubagents = &value
	case "max_context_tokens":
		file.MaxContextTokens = &value
	case "max_output_tokens":
		file.MaxOutputTokens = &value
	}
}

func clearConfigDuration(file *fileConfig, key string) {
	switch key {
	case "session_timeout":
		file.SessionTimeout = nil
	case "model_timeout":
		file.ModelTimeout = nil
	case "http_timeout":
		file.HTTPTimeout = nil
	case "catalog_timeout":
		file.CatalogTimeout = nil
	}
}

func setConfigDuration(file *fileConfig, key string, value time.Duration) {
	converted := configDuration(value)
	switch key {
	case "session_timeout":
		file.SessionTimeout = &converted
	case "model_timeout":
		file.ModelTimeout = &converted
	case "http_timeout":
		file.HTTPTimeout = &converted
	case "catalog_timeout":
		file.CatalogTimeout = &converted
	case "web_render_timeout":
		file.WebRenderTimeout = &converted
	}
}

func setConfigBool(file *fileConfig, key string, value bool) {
	switch key {
	case "require_usage":
		file.RequireUsage = &value
	case "log_requests":
		file.LogRequests = &value
	case "ui_rich":
		file.UIRich = &value
	case "ui_expand_all":
		file.UIExpandAll = &value
	}
}

// clearConfigSetting removes one key and reports whether it was present.
func clearConfigSetting(cfg config, file *fileConfig, key string) (bool, error) {
	switch key {
	case "model":
		return clearString(&file.Model)
	case "provider":
		return clearString(&file.Provider)
	case "workspace":
		return clearString(&file.Workspace)
	case "provider_base_url":
		return clearString(&file.ProviderBaseURL)
	case "models_dev_url":
		return clearString(&file.ModelsDevURL)
	case "provider_models_url":
		return clearString(&file.ProviderModelsURL)
	case "searxng_url":
		return clearString(&file.SearXNGURL)
	case "web_timeout":
		return clearDuration(&file.WebTimeout)
	case "web_fetch_provider":
		return clearString(&file.WebFetchProvider)
	case "web_fetch_url":
		return clearString(&file.WebFetchURL)
	case "web_fetch_key":
		return clearString(&file.WebFetchKey)
	case "web_allowed_origins":
		// An empty list cannot make either pair invalid, so clearing it is never
		// gated; SetSetting clears the same way.
		return clearStringList(&file.WebAllowedOrigins)
	case "web_render_url":
		changed, err := clearString(&file.WebRenderURL)
		if err != nil || !changed {
			return changed, err
		}
		return true, validateWebRenderPairForWrite(cfg, *file, key)
	case "web_render_key":
		return clearString(&file.WebRenderKey)
	case "web_render_timeout":
		return clearDuration(&file.WebRenderTimeout)
	case "image_generation_url":
		return clearString(&file.ImageGenerationURL)
	case "image_generation_model":
		return clearString(&file.ImageGenerationModel)
	case "image_generation_key":
		return clearString(&file.ImageGenerationKey)
	case "image_generation_timeout":
		return clearDuration(&file.ImageGenerationTimeout)
	case "model_generation_url":
		return clearString(&file.ModelGenerationURL)
	case "model_generation_model":
		return clearString(&file.ModelGenerationModel)
	case "model_generation_key":
		return clearString(&file.ModelGenerationKey)
	case "model_generation_timeout":
		return clearDuration(&file.ModelGenerationTimeout)
	case "thinking_effort":
		return clearString(&file.ThinkingEffort)
	case "max_turns":
		return clearInt(&file.MaxTurns)
	case "max_total_tokens":
		return clearInt(&file.MaxTotalTokens)
	case "max_subagents":
		return clearInt(&file.MaxSubagents)
	case "max_context_tokens":
		return clearInt(&file.MaxContextTokens)
	case "max_output_tokens":
		return clearInt(&file.MaxOutputTokens)
	case "session_timeout":
		return clearDuration(&file.SessionTimeout)
	case "model_timeout":
		return clearDuration(&file.ModelTimeout)
	case "http_timeout":
		return clearDuration(&file.HTTPTimeout)
	case "catalog_timeout":
		return clearDuration(&file.CatalogTimeout)
	case "require_usage":
		return clearBool(&file.RequireUsage)
	case "log_requests":
		return clearBool(&file.LogRequests)
	case "ui_rich":
		return clearBool(&file.UIRich)
	case "ui_expand_all":
		return clearBool(&file.UIExpandAll)
	case "ui_theme":
		return clearString(&file.UITheme)
	case "agent_overrides":
		return false, errors.New("agent_overrides is edited in /agents")
	default:
		return false, fmt.Errorf("unknown config setting %q", key)
	}
}

func clearString(value **string) (bool, error) {
	if *value == nil {
		return false, nil
	}
	*value = nil
	return true, nil
}

func clearStringList(value **[]string) (bool, error) {
	if *value == nil {
		return false, nil
	}
	*value = nil
	return true, nil
}

func clearInt(value **int) (bool, error) {
	if *value == nil {
		return false, nil
	}
	*value = nil
	return true, nil
}

func clearBool(value **bool) (bool, error) {
	if *value == nil {
		return false, nil
	}
	*value = nil
	return true, nil
}

func clearDuration(value **configDuration) (bool, error) {
	if *value == nil {
		return false, nil
	}
	*value = nil
	return true, nil
}
