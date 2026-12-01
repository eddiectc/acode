package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eddiectc/acode/internal/render"
	"github.com/eddiectc/aharness/agent"
	"github.com/eddiectc/aharness/engine"
	"github.com/eddiectc/aharness/model"
	"github.com/eddiectc/aharness/tools"
)

func TestConfigWebRenderDefaults(t *testing.T) {
	t.Parallel()
	cfg := cfgTestParseOK(t, cfgTestBaseArgs(t), nil)
	if cfg.WebRenderURL != "" || cfg.WebRenderKey != "" {
		t.Fatalf("default render config = %q/%q, want disabled", cfg.WebRenderURL, cfg.WebRenderKey)
	}
	if cfg.WebRenderTimeout != render.DefaultTimeout {
		t.Fatalf("timeout = %s, want %s", cfg.WebRenderTimeout, render.DefaultTimeout)
	}
}

func TestConfigWebRenderPrecedence(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	path := writeConfigFile(t, `{
		"model": "file-model",
		"workspace": "`+workspace+`",
		"web_allowed_origins": ["http://127.0.0.1:8888"],
		"web_render_url": "ws://127.0.0.1:9222",
		"web_render_key": "file-token",
		"web_render_timeout": "45s"
	}`)
	args := []string{"-task", "render", "-state-dir", t.TempDir(), "-config", path}

	t.Run("file", func(t *testing.T) {
		cfg := cfgTestParseOK(t, args, nil)
		if cfg.WebRenderURL != "ws://127.0.0.1:9222" || cfg.WebRenderKey != "file-token" {
			t.Fatalf("render config = %q/%q", cfg.WebRenderURL, cfg.WebRenderKey)
		}
		if cfg.WebRenderTimeout != 45*time.Second {
			t.Fatalf("timeout = %s", cfg.WebRenderTimeout)
		}
		for key, want := range map[string]string{
			"web_render_url":     "config file",
			"web_render_key":     "config file",
			"web_render_timeout": "config file",
		} {
			if got := cfg.SettingSources[key]; got != want {
				t.Errorf("%s source = %q, want %q", key, got, want)
			}
		}
	})

	t.Run("environment wins", func(t *testing.T) {
		cfg := cfgTestParseOK(t, args, map[string]string{
			"ACODE_WEB_RENDER_URL":     "http://127.0.0.1:9333",
			"ACODE_WEB_RENDER_KEY":     "env-token",
			"ACODE_WEB_RENDER_TIMEOUT": "20s",
		})
		if cfg.WebRenderURL != "http://127.0.0.1:9333" || cfg.WebRenderKey != "env-token" {
			t.Fatalf("render config = %q/%q", cfg.WebRenderURL, cfg.WebRenderKey)
		}
		if cfg.WebRenderTimeout != 20*time.Second {
			t.Fatalf("timeout = %s", cfg.WebRenderTimeout)
		}
		if got := cfg.SettingSources["web_render_url"]; got != "environment ACODE_WEB_RENDER_URL" {
			t.Errorf("url source = %q", got)
		}
	})

	t.Run("flag wins", func(t *testing.T) {
		cfg := cfgTestParseOK(t, append(args,
			"-web-render-url", "wss://example.test/devtools/browser/x",
			"-web-render-key", "flag-token",
			"-web-render-timeout", "90s",
		), map[string]string{"ACODE_WEB_RENDER_URL": "http://127.0.0.1:9333"})
		if cfg.WebRenderURL != "wss://example.test/devtools/browser/x" || cfg.WebRenderKey != "flag-token" {
			t.Fatalf("render config = %q/%q", cfg.WebRenderURL, cfg.WebRenderKey)
		}
		if cfg.WebRenderTimeout != 90*time.Second {
			t.Fatalf("timeout = %s", cfg.WebRenderTimeout)
		}
		if got := cfg.SettingSources["web_render_url"]; got != "flag -web-render-url" {
			t.Errorf("url source = %q", got)
		}
	})

	t.Run("empty environment means unset", func(t *testing.T) {
		cfg := cfgTestParseOK(t, args, map[string]string{
			"ACODE_WEB_RENDER_URL":     "",
			"ACODE_WEB_RENDER_KEY":     "",
			"ACODE_WEB_RENDER_TIMEOUT": "",
		})
		if cfg.WebRenderURL != "ws://127.0.0.1:9222" || cfg.WebRenderTimeout != 45*time.Second {
			t.Fatalf("empty environment masked the file layer: %q/%s", cfg.WebRenderURL, cfg.WebRenderTimeout)
		}
	})

	t.Run("empty flag clears", func(t *testing.T) {
		// An explicit empty flag means "no endpoint", not a malformed one, so an
		// operator can disable the render tool the file configures for one run.
		cfg := cfgTestParseOK(t, append(append([]string{}, args...),
			"-web-render-url", "", "-web-render-key", ""), nil)
		if cfg.WebRenderURL != "" || cfg.WebRenderKey != "" {
			t.Fatalf("render config = %q/%q, want both cleared", cfg.WebRenderURL, cfg.WebRenderKey)
		}
		if got := cfg.SettingSources["web_render_url"]; got != "flag -web-render-url" {
			t.Errorf("url source = %q", got)
		}
	})
}

func TestConfigWebRenderValidation(t *testing.T) {
	t.Parallel()
	base := append(cfgTestBaseArgs(t), "-web-allowed-origins", "http://127.0.0.1:8888")
	workspace := t.TempDir()

	for name, test := range map[string]struct {
		args []string
		env  map[string]string
		want string
	}{
		"ftp endpoint":       {[]string{"-web-render-url", "ftp://127.0.0.1:9222"}, nil, "-web-render-url"},
		"http endpoint path": {[]string{"-web-render-url", "http://127.0.0.1:9222/path"}, nil, "-web-render-url"},
		"endpoint userinfo":  {[]string{"-web-render-url", "ws://u:p@127.0.0.1:9222"}, nil, "-web-render-url"},
		"endpoint query":     {[]string{"-web-render-url", "ws://127.0.0.1:9222/?a=1"}, nil, "-web-render-url"},
		"bad key":            {[]string{"-web-render-url", "ws://127.0.0.1:9222", "-web-render-key", "bad\nkey"}, nil, "-web-render-key"},
		"zero timeout":       {[]string{"-web-render-timeout", "0s"}, nil, "-web-render-timeout"},
		"long timeout":       {[]string{"-web-render-timeout", "121s"}, nil, "-web-render-timeout"},
		"script from env":    {nil, map[string]string{"ACODE_WEB_RENDER_URL": "javascript:alert(1)"}, "ACODE_WEB_RENDER_URL"},
	} {
		t.Run(name, func(t *testing.T) {
			err := cfgTestParseErr(t, append(append([]string{}, base...), test.args...), test.env)
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
		})
	}

	t.Run("key requires endpoint", func(t *testing.T) {
		err := cfgTestParseErr(t, append(base, "-web-render-key", "orphan-token"), nil)
		if !strings.Contains(err.Error(), "web_render_key requires web_render_url") {
			t.Fatalf("error = %v", err)
		}
		if strings.Contains(err.Error(), "orphan-token") {
			t.Fatalf("error leaked the key: %v", err)
		}
	})

	t.Run("endpoint without origin is allowed", func(t *testing.T) {
		// web_allowed_origins is shared with web_fetch, so switching to
		// crawl4ai clears it; a startup error there would make that switch take
		// two variables. The tool denies every target instead.
		noOrigins := append(cfgTestBaseArgs(t), "-web-render-url", "ws://127.0.0.1:9222")
		cfg := cfgTestParseOK(t, noOrigins, nil)
		if cfg.WebRenderURL != "ws://127.0.0.1:9222" || len(cfg.WebAllowedOrigins) != 0 {
			t.Fatalf("render config = %q/%v", cfg.WebRenderURL, cfg.WebAllowedOrigins)
		}
		policy := webRenderPolicy(cfg)
		err := policy(nil, agent.ToolPolicyRequest{
			Name: render.ToolName,
			Args: []byte(`{"intent":"x","url":"http://127.0.0.1:8888/"}`),
		})
		if err == nil || !strings.Contains(err.Error(), "web_allowed_origins") {
			t.Fatalf("an empty list did not deny the target: %v", err)
		}
	})

	t.Run("file validates shape", func(t *testing.T) {
		path := writeConfigFile(t, `{
			"model": "file-model",
			"workspace": "`+workspace+`",
			"web_allowed_origins": ["http://127.0.0.1:8888"],
			"web_render_url": "ftp://127.0.0.1:9222"
		}`)
		err := cfgTestParseErr(t, append(cfgTestBaseArgs(t), "-config", path), nil)
		if !strings.Contains(err.Error(), "web_render_url") {
			t.Fatalf("error = %v", err)
		}
	})
}

func TestTUIHostSetsWebRenderSettings(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := dir + "/config.json"
	host := settingsHost(t, path, dir)

	// A key without an endpoint is refused; an endpoint without an origin is
	// accepted, as it is at startup.
	if err := host.SetSetting("web_render_key", "secret-token"); err == nil {
		t.Fatal("a key without an endpoint was saved")
	}
	// An endpoint without an origin is saved, as it is accepted at startup.
	if err := host.SetSetting("web_render_url", "ws://127.0.0.1:9222"); err != nil {
		t.Fatalf("SetSetting(web_render_url) without an origin: %v", err)
	}
	if err := host.SetSetting("web_allowed_origins", "http://127.0.0.1:8888"); err != nil {
		t.Fatalf("SetSetting(web_allowed_origins): %v", err)
	}
	if err := host.SetSetting("web_render_url", "ws://127.0.0.1:9222"); err != nil {
		t.Fatalf("SetSetting(web_render_url): %v", err)
	}
	if err := host.SetSetting("web_render_key", "secret-token"); err != nil {
		t.Fatalf("SetSetting(web_render_key): %v", err)
	}
	if err := host.SetSetting("web_render_timeout", "45s"); err != nil {
		t.Fatalf("SetSetting(web_render_timeout): %v", err)
	}

	loaded, err := loadFileConfig(path, true)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if consulted := strDeref(loaded.WebRenderURL); consulted != "ws://127.0.0.1:9222" {
		t.Errorf("web_render_url = %q", consulted)
	}
	if key := strDeref(loaded.WebRenderKey); key != "secret-token" {
		t.Errorf("web_render_key = %q", key)
	}
	if timeout := durationDeref(loaded.WebRenderTimeout); timeout != 45*time.Second {
		t.Errorf("web_render_timeout = %s", timeout)
	}

	view := host.Settings()
	secret := fieldByKey(t, view, "web_render_key")
	if secret.Value != "" || secret.Display != "set" {
		t.Fatalf("web_render_key field = %+v, want a masked saved value", secret)
	}
	if rendered := strings.Contains(strings.Join([]string{view.Warning, secret.Detail}, " "), "secret-token"); rendered {
		t.Fatalf("settings view exposed the saved secret")
	}

	// Removing the origin while a render endpoint exists is accepted, and
	// removing the endpoint while a key remains is refused.
	if err := host.ResetSetting("web_allowed_origins"); err != nil {
		t.Fatalf("ResetSetting(web_allowed_origins): %v", err)
	}
	if err := host.ResetSetting("web_render_key"); err != nil {
		t.Fatalf("ResetSetting(web_render_key): %v", err)
	}
	if err := host.ResetSetting("web_render_url"); err != nil {
		t.Fatalf("ResetSetting(web_render_url): %v", err)
	}
	if err := host.ResetSetting("web_allowed_origins"); err != nil {
		t.Fatalf("ResetSetting(web_allowed_origins): %v", err)
	}
}

func TestRemovingTheRenderEndpointUnderAHigherLayerKeyIsRefused(t *testing.T) {
	t.Parallel()
	// Clearing a key or the origin list cannot invalidate a pair, so neither is
	// gated and no test can distinguish a gate from its absence. Removing the
	// endpoint can: a key from a higher layer still needs it, and the next
	// startup would refuse the mix, so both spellings of the clear are refused.
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{
		"web_render_url": "ws://127.0.0.1:9222",
		"web_render_key": "secret-token"
	}`), 0o600); err != nil {
		t.Fatalf("seed render config: %v", err)
	}
	host := settingsHost(t, path, dir)
	host.cfg.WebRenderKey = "secret-token"
	host.cfg.SettingSources = map[string]string{"web_render_key": "environment ACODE_WEB_RENDER_KEY"}
	for name, clear := range map[string]func() error{
		"SetSetting":   func() error { return host.SetSetting("web_render_url", "") },
		"ResetSetting": func() error { return host.ResetSetting("web_render_url") },
	} {
		if err := clear(); err == nil || !strings.Contains(err.Error(), "web_render_url") {
			t.Fatalf("%s(web_render_url) = %v, want a refusal naming the key", name, err)
		}
	}
	loaded, err := loadFileConfig(path, true)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if loaded.WebRenderURL == nil {
		t.Fatal("a refused clear removed the endpoint")
	}
}

func TestAgentDefinitionsMayGrantWebRender(t *testing.T) {
	t.Parallel()
	stateDir := t.TempDir()
	dir := filepath.Join(stateDir, "agents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := `name: renderer
description: Measures a locally served page.
tools: read_file, web_render
---
Render and measure the page.
`
	if err := os.WriteFile(filepath.Join(dir, "renderer.md"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	catalog := agent.LoadAgentsWithTools(nil, stateDir, acodeCustomToolNames())
	if len(catalog.Warnings) != 0 {
		t.Fatalf("warnings = %v", catalog.Warnings)
	}
	if len(catalog.Agents) != 1 {
		t.Fatalf("agents = %+v", catalog.Agents)
	}
	definition := catalog.Agents[0]
	if !definition.Valid() {
		t.Fatalf("definition invalid: %s", definition.Err)
	}
	if !slices.Contains(definition.Tools, render.ToolName) || !slices.Contains(definition.Tools, tools.NameReadFile) {
		t.Fatalf("tools = %v, want web_render and read_file", definition.Tools)
	}

	// Without the custom name the SDK drops the definition, which is why the
	// discovery call sites take it.
	without := agent.LoadAgentsWithTools(nil, stateDir, nil)
	if len(without.Agents) != 0 || len(without.Invalid) != 1 {
		t.Fatalf("without custom names: agents=%+v invalid=%+v", without.Agents, without.Invalid)
	}
}

func TestUsageListsEveryRenderEnvironmentVariable(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	_, err := parseConfig([]string{"-h"}, func(string) string { return "" }, &out)
	if err == nil {
		t.Fatal("-h returned no error")
	}
	help := out.String()
	for _, name := range []string{"ACODE_WEB_RENDER_URL", "ACODE_WEB_RENDER_KEY", "ACODE_WEB_RENDER_TIMEOUT"} {
		if !strings.Contains(help, name) {
			t.Errorf("-h does not mention %s", name)
		}
	}
	if strings.Contains(help, "ACODE_WEB_RENDER_KEY=") {
		t.Errorf("-h echoed a render key value")
	}
}

func TestRegisterWebRenderFollowsTheRecordedContract(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		mode     engine.Mode
		recorded bool
		want     bool
	}{
		{"new session", engine.ModeNew, false, true},
		{"new session with a recorded set", engine.ModeNew, true, true},
		{"resume before the tool", engine.ModeResume, false, false},
		{"resume of a render-era session", engine.ModeResume, true, true},
		{"fork before the tool", engine.ModeFork, false, false},
		{"fork of a render-era session", engine.ModeFork, true, true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := registerWebRender(test.mode, test.recorded); got != test.want {
				t.Fatalf("registerWebRender(%v, %v) = %v, want %v", test.mode, test.recorded, got, test.want)
			}
		})
	}
}

func TestRecordsWebRenderNamesTheTool(t *testing.T) {
	t.Parallel()
	if recordsWebRender(nil) {
		t.Error("an empty contract records web_render")
	}
	other := []agent.CustomTool{{Schema: model.ToolSchema{Name: "other_tool", Description: "x", Parameters: []byte(`{}`)}}}
	if recordsWebRender(other) {
		t.Error("a contract recording only another custom tool records web_render")
	}
	if !recordsWebRender(webRenderCustomTools()) {
		t.Error("the acode declaration is not recognised")
	}
}

func TestUnattendedRunsRequireTheOriginsFlag(t *testing.T) {
	t.Parallel()
	allowed := agent.ToolPolicyRequest{Name: render.ToolName, Args: []byte(`{"intent":"x","url":"http://127.0.0.1:8888/"}`)}

	// A list from the environment or the config file is not approval.
	inherited := config{
		Mode:                     ModeBatch,
		WebRenderURL:             "ws://127.0.0.1:9222",
		WebAllowedOrigins:        []string{"http://127.0.0.1:8888"},
		WebAllowedOriginsFlagged: false,
	}
	if err := webRenderPolicy(inherited)(nil, allowed); err == nil {
		t.Fatal("batch ran web_render with origins from a lower layer")
	} else if !strings.Contains(err.Error(), "-web-allowed-origins") {
		t.Errorf("denial does not name the flag: %v", err)
	}

	// -ui-json is scriptable and can be seeded, so it has the same rule: a
	// client connection is not an approval.
	headless := inherited
	headless.Mode = ModeUIJSON
	if err := webRenderPolicy(headless)(nil, allowed); err == nil {
		t.Fatal("-ui-json ran web_render with origins from a lower layer")
	}

	// The same configuration is fine in the terminal TUI, where the operator can
	// answer for the reach.
	interactive := inherited
	interactive.Mode = ModeTUI
	if err := webRenderPolicy(interactive)(nil, allowed); err != nil {
		t.Fatalf("the TUI denied a configured origin: %v", err)
	}

	flagged := inherited
	flagged.WebAllowedOriginsFlagged = true
	if err := webRenderPolicy(flagged)(nil, allowed); err != nil {
		t.Fatalf("batch denied an explicitly approved origin: %v", err)
	}
	flaggedHeadless := flagged
	flaggedHeadless.Mode = ModeUIJSON
	if err := webRenderPolicy(flaggedHeadless)(nil, allowed); err != nil {
		t.Fatalf("-ui-json denied an explicitly approved origin: %v", err)
	}

	// An unconfigured endpoint is reported by the tool, not denied here.
	unconfigured := config{Mode: ModeBatch, WebAllowedOriginsFlagged: false}
	if err := webRenderPolicy(unconfigured)(nil, allowed); err != nil {
		t.Fatalf("an unconfigured endpoint was denied by policy: %v", err)
	}

	// The flag approves the unattended gate only; the origin check still applies.
	outside := agent.ToolPolicyRequest{Name: render.ToolName, Args: []byte(`{"intent":"x","url":"http://127.0.0.1:9999/"}`)}
	if err := webRenderPolicy(flagged)(nil, outside); err == nil {
		t.Fatal("the unattended gate replaced the origin check")
	}
}

func TestWebRenderApprovalRequiredFollowsTheFrontEnd(t *testing.T) {
	t.Parallel()
	for _, mode := range []Mode{ModeBatch, ModeUIJSON} {
		if !webRenderApprovalRequired(mode) {
			t.Errorf("mode %d does not require the flag", mode)
		}
	}
	if webRenderApprovalRequired(ModeTUI) {
		t.Error("the terminal TUI requires the flag")
	}
}

func TestConfigRecordsWhetherTheOriginsCameFromTheFlag(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	path := writeConfigFile(t, `{
		"model": "file-model",
		"workspace": "`+workspace+`",
		"web_allowed_origins": ["http://127.0.0.1:8888"]
	}`)
	base := []string{"-task", "render", "-state-dir", t.TempDir(), "-config", path}

	if cfg := cfgTestParseOK(t, base, nil); cfg.WebAllowedOriginsFlagged {
		t.Error("a config-file list counted as the flag")
	}
	if cfg := cfgTestParseOK(t, base, map[string]string{"ACODE_WEB_ALLOWED_ORIGINS": "http://127.0.0.1:8888"}); cfg.WebAllowedOriginsFlagged {
		t.Error("an environment list counted as the flag")
	}
	flagged := cfgTestParseOK(t, append(base, "-web-allowed-origins", "http://127.0.0.1:8888"), nil)
	if !flagged.WebAllowedOriginsFlagged {
		t.Error("the flag was not recorded")
	}
	// An explicit empty flag clears the list, which cannot approve anything.
	cleared := cfgTestParseOK(t, append(base, "-web-allowed-origins", ""), nil)
	if cleared.WebAllowedOriginsFlagged {
		t.Error("an empty flag counted as approval")
	}
}

func TestWebRenderPolicyDeniesUnlistedTargets(t *testing.T) {
	t.Parallel()
	configured := config{
		WebRenderURL:      "ws://127.0.0.1:9222",
		WebAllowedOrigins: []string{"http://127.0.0.1:8888"},
	}
	policy := webRenderPolicy(configured)
	request := agent.ToolPolicyRequest{Name: render.ToolName, Args: []byte(`{"intent":"x","url":"http://127.0.0.1:9999/"}`)}
	if err := policy(nil, request); err == nil {
		t.Fatal("an unlisted target was permitted")
	}
	allowed := agent.ToolPolicyRequest{Name: render.ToolName, Args: []byte(`{"intent":"x","url":"http://127.0.0.1:8888/"}`)}
	if err := policy(nil, allowed); err != nil {
		t.Fatalf("an allowed target was denied: %v", err)
	}
	other := agent.ToolPolicyRequest{Name: "read_file", Args: []byte(`{"intent":"x","path":"a"}`)}
	if err := policy(nil, other); err != nil {
		t.Fatalf("an unrelated tool was denied: %v", err)
	}
}
