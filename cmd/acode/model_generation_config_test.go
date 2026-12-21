package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eddiectc/acode/internal/tui"
	"github.com/eddiectc/aharness/engine"
	"github.com/eddiectc/aharness/tools"
)

func TestConfigModelGenerationDefaults(t *testing.T) {
	t.Parallel()
	cfg := cfgTestParseOK(t, cfgTestBaseArgs(t), nil)
	if cfg.ModelGenerationURL != "" || cfg.ModelGenerationModel != "" || cfg.ModelGenerationKey != "" {
		t.Fatalf("default model generation config = %q/%q/%q, want unconfigured",
			cfg.ModelGenerationURL, cfg.ModelGenerationModel, cfg.ModelGenerationKey)
	}
	if cfg.ModelGenerationTimeout != tools.ModelGenerationTimeoutDefault {
		t.Fatalf("timeout = %s, want %s", cfg.ModelGenerationTimeout, tools.ModelGenerationTimeoutDefault)
	}
	for _, key := range []string{
		"model_generation_url",
		"model_generation_model",
		"model_generation_key",
		"model_generation_timeout",
	} {
		if got := cfg.SettingSources[key]; got != "default" {
			t.Errorf("%s source = %q, want default", key, got)
		}
	}
}

func TestConfigModelGenerationPrecedence(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	path := writeConfigFile(t, `{
		"model": "file-model",
		"workspace": "`+workspace+`",
		"model_generation_url": "https://models.file.test/v1/",
		"model_generation_model": "file-3d-model",
		"model_generation_key": "file-model-token",
		"model_generation_timeout": "45s"
	}`)
	args := []string{"-task", "mesh", "-state-dir", t.TempDir(), "-config", path}

	t.Run("file", func(t *testing.T) {
		cfg := cfgTestParseOK(t, args, nil)
		if cfg.ModelGenerationURL != "https://models.file.test/v1" ||
			cfg.ModelGenerationModel != "file-3d-model" ||
			cfg.ModelGenerationKey != "file-model-token" {
			t.Fatalf("model generation config = %q/%q/%q",
				cfg.ModelGenerationURL, cfg.ModelGenerationModel, cfg.ModelGenerationKey)
		}
		if cfg.ModelGenerationTimeout != 45*time.Second {
			t.Fatalf("timeout = %s", cfg.ModelGenerationTimeout)
		}
		for key, want := range map[string]string{
			"model_generation_url":     "config file",
			"model_generation_model":   "config file",
			"model_generation_key":     "config file",
			"model_generation_timeout": "config file",
		} {
			if got := cfg.SettingSources[key]; got != want {
				t.Errorf("%s source = %q, want %q", key, got, want)
			}
		}
	})

	t.Run("environment wins", func(t *testing.T) {
		cfg := cfgTestParseOK(t, args, map[string]string{
			"ACODE_MODEL_GENERATION_URL":     "http://127.0.0.1:9100/v1/",
			"ACODE_MODEL_GENERATION_MODEL":   "env-3d-model",
			"ACODE_MODEL_GENERATION_KEY":     "env-model-token",
			"ACODE_MODEL_GENERATION_TIMEOUT": "20s",
		})
		if cfg.ModelGenerationURL != "http://127.0.0.1:9100/v1" ||
			cfg.ModelGenerationModel != "env-3d-model" ||
			cfg.ModelGenerationKey != "env-model-token" {
			t.Fatalf("model generation config = %q/%q/%q",
				cfg.ModelGenerationURL, cfg.ModelGenerationModel, cfg.ModelGenerationKey)
		}
		if cfg.ModelGenerationTimeout != 20*time.Second {
			t.Fatalf("timeout = %s", cfg.ModelGenerationTimeout)
		}
		if got := cfg.SettingSources["model_generation_url"]; got != "environment ACODE_MODEL_GENERATION_URL" {
			t.Errorf("url source = %q", got)
		}
	})

	t.Run("flag wins", func(t *testing.T) {
		cfg := cfgTestParseOK(t, append(args,
			"-model-generation-url", "https://models.flag.test/v1/",
			"-model-generation-model", "flag-3d-model",
			"-model-generation-key", "flag-model-token",
			"-model-generation-timeout", "90s",
		), map[string]string{"ACODE_MODEL_GENERATION_URL": "http://127.0.0.1:9100/v1"})
		if cfg.ModelGenerationURL != "https://models.flag.test/v1" ||
			cfg.ModelGenerationModel != "flag-3d-model" ||
			cfg.ModelGenerationKey != "flag-model-token" {
			t.Fatalf("model generation config = %q/%q/%q",
				cfg.ModelGenerationURL, cfg.ModelGenerationModel, cfg.ModelGenerationKey)
		}
		if cfg.ModelGenerationTimeout != 90*time.Second {
			t.Fatalf("timeout = %s", cfg.ModelGenerationTimeout)
		}
		if got := cfg.SettingSources["model_generation_url"]; got != "flag -model-generation-url" {
			t.Errorf("url source = %q", got)
		}
	})

	t.Run("empty environment means unset", func(t *testing.T) {
		cfg := cfgTestParseOK(t, args, map[string]string{
			"ACODE_MODEL_GENERATION_URL":     "",
			"ACODE_MODEL_GENERATION_MODEL":   "",
			"ACODE_MODEL_GENERATION_KEY":     "",
			"ACODE_MODEL_GENERATION_TIMEOUT": "",
		})
		if cfg.ModelGenerationURL != "https://models.file.test/v1" || cfg.ModelGenerationTimeout != 45*time.Second {
			t.Fatalf("empty environment masked the file layer: %q/%s", cfg.ModelGenerationURL, cfg.ModelGenerationTimeout)
		}
	})

	t.Run("empty flags clear the provider", func(t *testing.T) {
		cfg := cfgTestParseOK(t, append(append([]string{}, args...),
			"-model-generation-url", "",
			"-model-generation-model", "",
			"-model-generation-key", "",
		), nil)
		if cfg.ModelGenerationURL != "" || cfg.ModelGenerationModel != "" || cfg.ModelGenerationKey != "" {
			t.Fatalf("model generation config = %q/%q/%q, want cleared",
				cfg.ModelGenerationURL, cfg.ModelGenerationModel, cfg.ModelGenerationKey)
		}
		if cfg.ModelGenerationTimeout != 45*time.Second {
			t.Fatalf("clearing the provider changed the timeout: %s", cfg.ModelGenerationTimeout)
		}
		if got := cfg.SettingSources["model_generation_url"]; got != "flag -model-generation-url" {
			t.Errorf("url source = %q", got)
		}
	})

	t.Run("layers combine", func(t *testing.T) {
		path := writeConfigFile(t, `{
			"model": "file-model",
			"workspace": "`+workspace+`",
			"model_generation_model": "file-3d-model"
		}`)
		cfg := cfgTestParseOK(t, []string{"-task", "mesh", "-state-dir", t.TempDir(), "-config", path},
			map[string]string{"ACODE_MODEL_GENERATION_URL": "https://models.env.test/v1"})
		if cfg.ModelGenerationURL != "https://models.env.test/v1" || cfg.ModelGenerationModel != "file-3d-model" {
			t.Fatalf("layered provider = %q/%q", cfg.ModelGenerationURL, cfg.ModelGenerationModel)
		}
		if got := cfg.SettingSources["model_generation_model"]; got != "config file" {
			t.Errorf("model source = %q", got)
		}
	})
}

func TestConfigModelGenerationValidation(t *testing.T) {
	t.Parallel()
	base := cfgTestBaseArgs(t)
	workspace := t.TempDir()

	for name, test := range map[string]struct {
		args []string
		env  map[string]string
		want string
	}{
		"ftp endpoint": {
			[]string{"-model-generation-url", "ftp://models.example.test/v1", "-model-generation-model", "m"},
			nil, "-model-generation-url",
		},
		"endpoint userinfo": {
			[]string{"-model-generation-url", "https://u:p@models.example.test/v1", "-model-generation-model", "m"},
			nil, "-model-generation-url",
		},
		"endpoint query": {
			[]string{"-model-generation-url", "https://models.example.test/v1?a=1", "-model-generation-model", "m"},
			nil, "-model-generation-url",
		},
		"zero timeout":      {[]string{"-model-generation-timeout", "0s"}, nil, "-model-generation-timeout"},
		"long timeout":      {[]string{"-model-generation-timeout", "901s"}, nil, "-model-generation-timeout"},
		"bad env endpoint":  {nil, map[string]string{"ACODE_MODEL_GENERATION_URL": "javascript:alert(1)"}, "ACODE_MODEL_GENERATION_URL"},
		"zero env timeout":  {nil, map[string]string{"ACODE_MODEL_GENERATION_TIMEOUT": "0s"}, "ACODE_MODEL_GENERATION_TIMEOUT"},
		"long env timeout":  {nil, map[string]string{"ACODE_MODEL_GENERATION_TIMEOUT": "901s"}, "ACODE_MODEL_GENERATION_TIMEOUT"},
		"bad env timeout":   {nil, map[string]string{"ACODE_MODEL_GENERATION_TIMEOUT": "soon"}, "ACODE_MODEL_GENERATION_TIMEOUT"},
		"endpoint no model": {[]string{"-model-generation-url", "https://models.example.test/v1"}, nil, "model is required"},
		"model no endpoint": {[]string{"-model-generation-model", "m"}, nil, "endpoint is required"},
		"key alone":         {[]string{"-model-generation-key", "orphan-model-secret"}, nil, "endpoint is required"},
		"key without model": {[]string{"-model-generation-url", "https://models.example.test/v1", "-model-generation-key", "orphan-model-secret"}, nil, "model is required"},
	} {
		t.Run(name, func(t *testing.T) {
			err := cfgTestParseErr(t, append(append([]string{}, base...), test.args...), test.env)
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
			if strings.Contains(err.Error(), "orphan-model-secret") {
				t.Fatalf("error leaked the key: %v", err)
			}
		})
	}

	t.Run("key shape error never echoes the key", func(t *testing.T) {
		err := cfgTestParseErr(t, append(base,
			"-model-generation-url", "https://models.example.test/v1",
			"-model-generation-model", "m",
			"-model-generation-key", "sk-secret-\x00-value",
		), nil)
		if !strings.Contains(err.Error(), "control characters") {
			t.Fatalf("error = %v, want the key shape rule", err)
		}
		if strings.Contains(err.Error(), "sk-secret") {
			t.Fatalf("error leaked the key: %v", err)
		}
	})

	t.Run("model shape", func(t *testing.T) {
		for name, model := range map[string]string{
			"control character": "bad\nmodel",
			"too long":          strings.Repeat("m", tools.MaxModelGenerationModelBytes+1),
		} {
			t.Run(name, func(t *testing.T) {
				err := cfgTestParseErr(t, append(base,
					"-model-generation-url", "https://models.example.test/v1",
					"-model-generation-model", model,
				), nil)
				if !strings.Contains(err.Error(), "3D model generation model") {
					t.Fatalf("error = %v, want the model rule", err)
				}
			})
		}
	})

	t.Run("clearing only the URL is an incomplete provider", func(t *testing.T) {
		path := writeConfigFile(t, `{
			"model": "file-model",
			"workspace": "`+workspace+`",
			"model_generation_url": "https://models.file.test/v1",
			"model_generation_model": "file-3d-model"
		}`)
		err := cfgTestParseErr(t, []string{"-task", "mesh", "-state-dir", t.TempDir(), "-config", path,
			"-model-generation-url", ""}, nil)
		if !strings.Contains(err.Error(), "endpoint is required") {
			t.Fatalf("error = %v, want the missing endpoint", err)
		}
	})

	t.Run("file validates shape", func(t *testing.T) {
		path := writeConfigFile(t, `{
			"model": "file-model",
			"workspace": "`+workspace+`",
			"model_generation_url": "ftp://models.example.test/v1"
		}`)
		err := cfgTestParseErr(t, append(cfgTestBaseArgs(t), "-config", path), nil)
		if !strings.Contains(err.Error(), "model_generation_url") || !strings.Contains(err.Error(), path) {
			t.Fatalf("error = %v, want the file key and path", err)
		}
	})

	t.Run("file validates timeout", func(t *testing.T) {
		path := writeConfigFile(t, `{
			"model": "file-model",
			"workspace": "`+workspace+`",
			"model_generation_timeout": "0s"
		}`)
		err := cfgTestParseErr(t, append(cfgTestBaseArgs(t), "-config", path), nil)
		if !strings.Contains(err.Error(), "model_generation_timeout") ||
			!strings.Contains(err.Error(), tools.ModelGenerationTimeoutMax.String()) {
			t.Fatalf("error = %v, want the timeout rule", err)
		}
	})

	t.Run("partial file fails startup", func(t *testing.T) {
		path := writeConfigFile(t, `{
			"model": "file-model",
			"workspace": "`+workspace+`",
			"model_generation_model": "file-3d-model"
		}`)
		err := cfgTestParseErr(t, append(cfgTestBaseArgs(t), "-config", path), nil)
		if !strings.Contains(err.Error(), "endpoint is required") {
			t.Fatalf("error = %v, want the missing endpoint", err)
		}
	})

	t.Run("invalid environment is reported even when the flag wins", func(t *testing.T) {
		err := cfgTestParseErr(t, append(base,
			"-model-generation-url", "https://models.example.test/v1",
			"-model-generation-model", "m",
		), map[string]string{"ACODE_MODEL_GENERATION_URL": "ftp://models.bad.test/v1"})
		if !strings.Contains(err.Error(), "ACODE_MODEL_GENERATION_URL") {
			t.Fatalf("error = %v, want the invalid environment layer", err)
		}
	})
}

func TestUsageListsEveryModelGenerationEnvironmentVariable(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	_, err := parseConfig([]string{"-h"}, cfgTestGetenv(map[string]string{
		"ACODE_MODEL_GENERATION_KEY": "env-model-secret",
	}), &out)
	if err == nil {
		t.Fatal("-h returned no error")
	}
	help := out.String()
	for _, name := range []string{
		"-model-generation-url",
		"-model-generation-model",
		"-model-generation-key",
		"-model-generation-timeout",
		"ACODE_MODEL_GENERATION_URL",
		"ACODE_MODEL_GENERATION_MODEL",
		"ACODE_MODEL_GENERATION_KEY",
		"ACODE_MODEL_GENERATION_TIMEOUT",
	} {
		if !strings.Contains(help, name) {
			t.Errorf("-h does not mention %s", name)
		}
	}
	if strings.Contains(help, "env-model-secret") {
		t.Errorf("-h echoed the environment key")
	}
}

func TestToolOptionsCarriesModelGeneration(t *testing.T) {
	t.Parallel()
	cfg := cfgTestParseOK(t, append(cfgTestBaseArgs(t),
		"-model-generation-url", "https://models.example.test/v1/",
		"-model-generation-model", "model-3d",
		"-model-generation-key", "model-secret",
		"-model-generation-timeout", "90s",
	), nil)
	opts := toolOptions(cfg, "", "")
	if opts.ModelGenerationURL != "https://models.example.test/v1" ||
		opts.ModelGenerationModel != "model-3d" ||
		opts.ModelGenerationKey != "model-secret" ||
		opts.ModelGenerationTimeout != 90*time.Second {
		t.Fatalf("model generation options = %q/%q/%q/%s",
			opts.ModelGenerationURL, opts.ModelGenerationModel, opts.ModelGenerationKey, opts.ModelGenerationTimeout)
	}
}

func TestTUIEngineSpecCarriesModelGenerationOptions(t *testing.T) {
	t.Parallel()
	cfg := cfgTestParseOK(t, append(cfgTestBaseArgs(t),
		"-model-generation-url", "https://models.example.test/v1/",
		"-model-generation-model", "model-3d",
		"-model-generation-key", "model-secret",
		"-model-generation-timeout", "90s",
	), nil)
	spec := tuiEngineSpec(cfg, engine.ModeNew, "", "", nil, false)
	if spec.ToolOptions.ModelGenerationURL != "https://models.example.test/v1" ||
		spec.ToolOptions.ModelGenerationModel != "model-3d" ||
		spec.ToolOptions.ModelGenerationKey != "model-secret" ||
		spec.ToolOptions.ModelGenerationTimeout != 90*time.Second {
		t.Fatalf("TUI model generation options = %q/%q/%q/%s",
			spec.ToolOptions.ModelGenerationURL, spec.ToolOptions.ModelGenerationModel,
			spec.ToolOptions.ModelGenerationKey, spec.ToolOptions.ModelGenerationTimeout)
	}
}

func TestTUIHostSetsModelGenerationSettings(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := dir + "/config.json"
	host := settingsHost(t, path, dir)

	// The URL first leaves a partial provider: the write succeeds and the view
	// warns, because the model can only be entered next.
	if err := host.SetSetting("model_generation_url", "https://models.example.test/v1/"); err != nil {
		t.Fatalf("SetSetting(model_generation_url): %v", err)
	}
	if view := host.Settings(); !strings.Contains(view.Warning, "3D model generation model is required") {
		t.Fatalf("warning = %q, want the missing model", view.Warning)
	}
	if err := host.SetSetting("model_generation_model", "model-3d"); err != nil {
		t.Fatalf("SetSetting(model_generation_model): %v", err)
	}
	if err := host.SetSetting("model_generation_key", "model-secret-token"); err != nil {
		t.Fatalf("SetSetting(model_generation_key): %v", err)
	}
	if err := host.SetSetting("model_generation_timeout", "45s"); err != nil {
		t.Fatalf("SetSetting(model_generation_timeout): %v", err)
	}

	loaded, err := loadFileConfig(path, true)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := strDeref(loaded.ModelGenerationURL); got != "https://models.example.test/v1" {
		t.Errorf("model_generation_url = %q", got)
	}
	if got := strDeref(loaded.ModelGenerationModel); got != "model-3d" {
		t.Errorf("model_generation_model = %q", got)
	}
	if got := strDeref(loaded.ModelGenerationKey); got != "model-secret-token" {
		t.Errorf("model_generation_key = %q", got)
	}
	if got := durationDeref(loaded.ModelGenerationTimeout); got != 45*time.Second {
		t.Errorf("model_generation_timeout = %s", got)
	}

	view := host.Settings()
	if view.Warning != "" {
		t.Fatalf("warning = %q, want none for a complete provider", view.Warning)
	}
	secret := fieldByKey(t, view, "model_generation_key")
	if secret.Value != "" || secret.Display != "set" || secret.Kind != tui.SettingSecret {
		t.Fatalf("model_generation_key field = %+v, want a masked saved value", secret)
	}
	if rendered := fmt.Sprintf("%+v", view); strings.Contains(rendered, "model-secret-token") {
		t.Fatalf("settings view exposed the saved secret: %s", rendered)
	}

	// A complete provider with an invalid key is refused and nothing is written.
	if err := host.SetSetting("model_generation_key", "bad\nkey"); err == nil {
		t.Fatal("a control-character key was saved")
	}
	loaded, err = loadFileConfig(path, true)
	if err != nil {
		t.Fatalf("reload after refused key: %v", err)
	}
	if got := strDeref(loaded.ModelGenerationKey); got != "model-secret-token" {
		t.Fatalf("a refused key write changed the saved key to %q", got)
	}

	// Removing the model leaves a partial provider the browser warns about.
	if err := host.ResetSetting("model_generation_model"); err != nil {
		t.Fatalf("ResetSetting(model_generation_model): %v", err)
	}
	if view := host.Settings(); !strings.Contains(view.Warning, "3D model generation model is required") {
		t.Fatalf("warning after removing the model = %q", view.Warning)
	}
	for _, key := range []string{"model_generation_key", "model_generation_timeout", "model_generation_url"} {
		if err := host.ResetSetting(key); err != nil {
			t.Fatalf("ResetSetting(%s): %v", key, err)
		}
	}
	loaded, err = loadFileConfig(path, true)
	if err != nil {
		t.Fatalf("reload after resets: %v", err)
	}
	if loaded.ModelGenerationURL != nil || loaded.ModelGenerationModel != nil ||
		loaded.ModelGenerationKey != nil || loaded.ModelGenerationTimeout != nil {
		t.Fatalf("config after resetting every model generation key = %+v", loaded)
	}
}
