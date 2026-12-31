package main

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/eddiectc/acode/internal/render"
	"github.com/eddiectc/aharness/agent"
	"github.com/eddiectc/aharness/engine"
	"github.com/eddiectc/aharness/model"
	"github.com/eddiectc/aharness/tools"
)

// runSelection is the per-run model choice. It never rewrites the session
// contract: each run passes it as engine.RunSpec, so a picker selection applies
// to the next run only and a failed selection leaves the session unchanged.
// The image capability travels with it, so read_image's gate follows a model
// switch on the very next run instead of waiting for a new session.
type runSelection struct {
	model      string
	dialect    model.Dialect
	baseURL    string
	limits     agent.Limits
	pricing    model.Pricing
	effort     string
	imageInput *bool
}

// selectionFromSpec starts the next-run selection from the engine's resolved
// session contract.
func selectionFromSpec(spec engine.Spec) runSelection {
	return runSelection{
		model:      spec.Model,
		dialect:    model.Dialect(spec.Dialect),
		baseURL:    spec.BaseURL,
		limits:     spec.Limits,
		pricing:    spec.Pricing,
		effort:     effortValue(spec.ThinkingEffort),
		imageInput: spec.ToolOptions.ImageInput,
	}
}

// effortValue dereferences the engine's tri-state thinking effort. Nil means
// inherit, so it is the caller's recorded or default value.
func effortValue(effort *string) string {
	if effort == nil {
		return ""
	}
	return *effort
}

// effortOption returns the tri-state override the engine expects. The empty
// string is an explicit provider default, so a cleared inherited effort is
// sent as an override rather than omitted.
func (s runSelection) effortOption() *string {
	effort := s.effort
	return &effort
}

// applyResolvedSpec records the engine's resolved session contract in the app
// configuration. Per-run model choices live in runSelection instead, so a
// picker selection never rewrites these values.
func applyResolvedSpec(cfg *config, spec engine.Spec) {
	cfg.Provider = spec.Provider
	cfg.Model = spec.Model
	cfg.Dialect = model.Dialect(spec.Dialect)
	cfg.BaseURL = spec.BaseURL
	cfg.Workspace = spec.Workspace
	cfg.Limits = spec.Limits
	cfg.MaxContextTokens = spec.Limits.MaxContextTokens
	cfg.MaxOutputTokens = spec.Limits.MaxOutputTokens
	cfg.InputLimit = spec.Limits.MaxInputTokens
	cfg.Pricing = spec.Pricing
	cfg.PromptVersion = spec.PromptVersion
	cfg.ToolsetVersion = spec.ToolsetVersion
	cfg.Agent = spec.Agent
	cfg.ThinkingEffort = effortValue(spec.ThinkingEffort)
	// The tool options are the opened host's, so the image capability recorded
	// here is the one read_image actually gates on.
	cfg.ImageInput = spec.ToolOptions.ImageInput
}

// batchRootGrant returns the root-only grant for a batch-created session: every
// tool of the recorded version except delegate, intersected with the recorded
// session grant when there is one. The session grant itself stays unset, so the
// recorded contract remains complete; narrowing the root is what makes a
// session first created by batch permanently non-delegating, even when a TUI
// later resumes it.
func batchRootGrant(recorded []string, toolsetVersion string, custom bool) ([]string, error) {
	names, err := tools.NamesFor(toolsetVersion)
	if err != nil {
		return nil, err
	}
	root := make([]string, 0, len(names))
	for _, name := range names {
		if name == tools.NameDelegate {
			continue
		}
		if recorded != nil && !slices.Contains(recorded, name) {
			continue
		}
		root = append(root, name)
	}
	if custom && (recorded == nil || slices.Contains(recorded, render.ToolName)) {
		root = append(root, render.ToolName)
	}
	return root, nil
}

// newCompleterFor builds the adapter for one run's dialect and provider
// endpoint. The endpoint is passed rather than read from a shared config so a
// per-run model switch that changes the base URL reaches the new server for
// both the root run and its children. An unknown dialect is rejected rather
// than silently mapped onto Chat.
func newCompleterFor(dialect model.Dialect, baseURL, token string, timeout time.Duration, userAgent, sessionID string) model.Completer {
	switch dialect {
	case model.DialectResponses:
		return model.NewOpenAIResponses(baseURL, token, sessionID, userAgent, timeout)
	case model.DialectChat:
		return model.NewOpenAIChat(baseURL, token, sessionID, userAgent, timeout)
	case model.DialectGemini:
		return model.NewGemini(baseURL, token, sessionID, userAgent, timeout)
	case model.DialectAnthropic:
		return model.NewAnthropic(baseURL, token, sessionID, userAgent, timeout)
	default:
		return rejectingCompleter{err: fmt.Errorf("unsupported provider dialect %q", dialect)}
	}
}

// supportedDialect reports whether acode builds an adapter for d. A recorded
// session naming a dialect acode cannot construct is rejected instead of
// replaying against the wrong wire format.
func supportedDialect(dialect model.Dialect) bool {
	switch dialect {
	case model.DialectChat, model.DialectResponses, model.DialectGemini, model.DialectAnthropic:
		return true
	default:
		return false
	}
}

// rejectingCompleter fails one model call with the construction error. The
// SDK can add dialects; this arm keeps an unhandled one from silently
// talking Chat to an endpoint it does not match.
type rejectingCompleter struct{ err error }

func (c rejectingCompleter) Complete(context.Context, model.Request) (model.Response, error) {
	return model.Response{}, c.err
}
