package main

import (
	"context"
	"errors"

	"github.com/eddiectc/acode/internal/render"
	"github.com/eddiectc/aharness/agent"
	"github.com/eddiectc/aharness/engine"
	"github.com/eddiectc/aharness/tools"
)

// webRenderConfig returns the operator configuration for web_render.
func webRenderConfig(cfg config) render.Config {
	return render.Config{
		URL:            cfg.WebRenderURL,
		Key:            cfg.WebRenderKey,
		Timeout:        cfg.WebRenderTimeout,
		AllowedOrigins: cfg.WebAllowedOrigins,
	}
}

// webRenderCustomTools returns the declaration recorded in session_start. It is
// supplied on every new session and on every session whose recorded contract
// already names the tool; see registerWebRender.
func webRenderCustomTools() []agent.CustomTool {
	return []agent.CustomTool{{Schema: render.Schema(), ConcurrencySafe: false}}
}

// newToolRegistry returns the per-run registry factory. It always builds the
// built-in registry first, so work directories, search, web fetch, and the
// todo list keep their engine-supplied behavior, then registers web_render and
// wires the registry's image normalizer into its screenshot path.
func newToolRegistry(cfg config) func(*tools.Workspace, string, string, string) (*tools.Registry, error) {
	return func(ws *tools.Workspace, _ string, workDir, tmpDir string) (*tools.Registry, error) {
		registry := tools.NewRegistry(ws, toolOptions(cfg, tmpDir, workDir))
		tool, err := render.New(webRenderConfig(cfg))
		if err != nil {
			return nil, err
		}
		tool.SetImageNormalizer(registry.NormalizeImage)
		if err := registry.Register(render.Schema(), tool.Run, false); err != nil {
			return nil, err
		}
		return registry, nil
	}
}

// webRenderPolicy returns the host approval gate. A call to web_render is
// denied unless every target it names is in web_allowed_origins; a denial is
// the SDK's permission_denied result. Every other tool passes through.
//
// An unattended run adds one condition: the operator must have named the
// origins with -web-allowed-origins on this invocation. Nobody is present to
// approve a reach into a local origin, so the flag is the approval, and a list
// inherited from the environment or the config file is not. The tool stays in
// the root grant when the flag is missing, because omitting it would record a
// narrowed root grant that resume inherits, and the operator's next interactive
// run would lose the tool permanently.
func webRenderPolicy(cfg config) func(context.Context, agent.ToolPolicyRequest) error {
	renderCfg := webRenderConfig(cfg)
	approved := !webRenderApprovalRequired(cfg.Mode) || cfg.WebAllowedOriginsFlagged
	return func(_ context.Context, req agent.ToolPolicyRequest) error {
		if req.Name != render.ToolName {
			return nil
		}
		// An unconfigured endpoint is the more useful fact, so the tool answers
		// unavailable rather than the run being denied for a missing flag.
		if renderCfg.URL != "" && !approved {
			return errors.New("web_render is denied: name the origins to reach with -web-allowed-origins on this invocation")
		}
		return renderCfg.CheckRequest(req.Args)
	}
}

// webRenderApprovalRequired reports whether a run needs the origins named on
// this invocation. The terminal TUI has an operator who can answer for a reach
// into a local origin. -batch and -ui-json do not: both run without a terminal,
// both can be seeded with -task, and neither protocol exposes a per-call
// approval, so the flag is the only approval present in the process.
func webRenderApprovalRequired(mode Mode) bool {
	return mode != ModeTUI
}

// registerWebRender reports whether this construction may carry web_render.
// A new session records it. Resume and fork keep the recorded contract: a
// session created before the tool existed records no custom tool and must stay
// exactly that, while one created since records web_render and is verified
// against the current schema by the engine.
func registerWebRender(mode engine.Mode, recordedCustom bool) bool {
	if mode == engine.ModeNew {
		return true
	}
	return recordedCustom
}

// recordsWebRender reports whether a recorded contract declares web_render.
// acode registers no other tool: on resume the engine refuses a recorded tool
// acode cannot supply, and on fork it replaces the recorded set only when acode
// supplies one, so a record holding only a foreign tool keeps it and fails its
// first run.
func recordsWebRender(custom []agent.CustomTool) bool {
	for _, tool := range custom {
		if tool.Schema.Name == render.ToolName {
			return true
		}
	}
	return false
}

// acodeCustomToolNames lists the custom tools agent definitions may grant.
// Discovery must be told them, or a role that grants one is dropped.
func acodeCustomToolNames() []string {
	return []string{render.ToolName}
}
