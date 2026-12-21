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

func TestConfigImageGenerationDefaults(t *testing.T) {
	t.Parallel()
	cfg := cfgTestParseOK(t, cfgTestBaseArgs(t), nil)
	if cfg.ImageGenerationURL != "" || cfg.ImageGenerationModel != "" || cfg.ImageGenerationKey != "" {
		t.Fatalf("default image generation config = %q/%q/%q, want unconfigured",
			cfg.ImageGenerationURL, cfg.ImageGenerationModel, cfg.ImageGenerationKey)
	}
	if cfg.ImageGenerationTimeout != tools.ImageTimeoutDefault {
		t.Fatalf("timeout = %s, want %s", cfg.ImageGenerationTimeout, tools.ImageTimeoutDefault)
	}
	for _, key := range []string{
		"image_generation_url",
		"image_generation_model",
		"image_generation_key",
		"image_generation_timeout",
	} {
		if got := cfg.SettingSources[key]; got != "default" {
			t.Errorf("%s source = %q, want default", key, got)
		}
	}
}

func TestConfigImageGenerationPrecedence(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	path := writeConfigFile(t, `{
		"model": "file-model",
		"workspace": "`+workspace+`",
		"image_generation_url": "https://images.file.test/v1/",
		"image_generation_model": "file-image-model",
		"image_generation_key": "file-image-token",
		"image_generation_timeout": "45s"
	}`)
	args := []string{"-task", "draw", "-state-dir", t.TempDir(), "-config", path}

	t.Run("file", func(t *testing.T) {
		cfg := cfgTestParseOK(t, args, nil)
		if cfg.ImageGenerationURL != "https://images.file.test/v1" ||
			cfg.ImageGenerationModel != "file-image-model" ||
			cfg.ImageGenerationKey != "file-image-token" {
			t.Fatalf("image generation config = %q/%q/%q",
				cfg.ImageGenerationURL, cfg.ImageGenerationModel, cfg.ImageGenerationKey)
		}
		if cfg.ImageGenerationTimeout != 45*time.Second {
			t.Fatalf("timeout = %s", cfg.ImageGenerationTimeout)
		}
		for key, want := range map[string]string{
			"image_generation_url":     "config file",
			"image_generation_model":   "config file",
			"image_generation_key":     "config file",
			"image_generation_timeout": "config file",
		} {
			if got := cfg.SettingSources[key]; got != want {
				t.Errorf("%s source = %q, want %q", key, got, want)
			}
		}
	})

	t.Run("environment wins", func(t *testing.T) {
		cfg := cfgTestParseOK(t, args, map[string]string{
			"ACODE_IMAGE_GENERATION_URL":     "http://127.0.0.1:9000/v1/",
			"ACODE_IMAGE_GENERATION_MODEL":   "env-image-model",
			"ACODE_IMAGE_GENERATION_KEY":     "env-image-token",
			"ACODE_IMAGE_GENERATION_TIMEOUT": "20s",
		})
		if cfg.ImageGenerationURL != "http://127.0.0.1:9000/v1" ||
			cfg.ImageGenerationModel != "env-image-model" ||
			cfg.ImageGenerationKey != "env-image-token" {
			t.Fatalf("image generation config = %q/%q/%q",
				cfg.ImageGenerationURL, cfg.ImageGenerationModel, cfg.ImageGenerationKey)
		}
		if cfg.ImageGenerationTimeout != 20*time.Second {
			t.Fatalf("timeout = %s", cfg.ImageGenerationTimeout)
		}
		if got := cfg.SettingSources["image_generation_url"]; got != "environment ACODE_IMAGE_GENERATION_URL" {
			t.Errorf("url source = %q", got)
		}
	})

	t.Run("flag wins", func(t *testing.T) {
		cfg := cfgTestParseOK(t, append(args,
			"-image-generation-url", "https://images.flag.test/v1/",
			"-image-generation-model", "flag-image-model",
			"-image-generation-key", "flag-image-token",
			"-image-generation-timeout", "90s",
		), map[string]string{"ACODE_IMAGE_GENERATION_URL": "http://127.0.0.1:9000/v1"})
		if cfg.ImageGenerationURL != "https://images.flag.test/v1" ||
			cfg.ImageGenerationModel != "flag-image-model" ||
			cfg.ImageGenerationKey != "flag-image-token" {
			t.Fatalf("image generation config = %q/%q/%q",
				cfg.ImageGenerationURL, cfg.ImageGenerationModel, cfg.ImageGenerationKey)
		}
		if cfg.ImageGenerationTimeout != 90*time.Second {
			t.Fatalf("timeout = %s", cfg.ImageGenerationTimeout)
		}
		if got := cfg.SettingSources["image_generation_url"]; got != "flag -image-generation-url" {
			t.Errorf("url source = %q", got)
		}
	})

	t.Run("empty environment means unset", func(t *testing.T) {
		cfg := cfgTestParseOK(t, args, map[string]string{
			"ACODE_IMAGE_GENERATION_URL":     "",
			"ACODE_IMAGE_GENERATION_MODEL":   "",
			"ACODE_IMAGE_GENERATION_KEY":     "",
			"ACODE_IMAGE_GENERATION_TIMEOUT": "",
		})
		if cfg.ImageGenerationURL != "https://images.file.test/v1" || cfg.ImageGenerationTimeout != 45*time.Second {
			t.Fatalf("empty environment masked the file layer: %q/%s", cfg.ImageGenerationURL, cfg.ImageGenerationTimeout)
		}
	})

	t.Run("empty flags clear the provider", func(t *testing.T) {
		// Every configured field has to be cleared together: an endpoint without
		// a model is a config error, so clearing only the URL is exercised in the
		// validation test below.
		cfg := cfgTestParseOK(t, append(append([]string{}, args...),
			"-image-generation-url", "",
			"-image-generation-model", "",
			"-image-generation-key", "",
		), nil)
		if cfg.ImageGenerationURL != "" || cfg.ImageGenerationModel != "" || cfg.ImageGenerationKey != "" {
			t.Fatalf("image generation config = %q/%q/%q, want cleared",
				cfg.ImageGenerationURL, cfg.ImageGenerationModel, cfg.ImageGenerationKey)
		}
		if cfg.ImageGenerationTimeout != 45*time.Second {
			t.Fatalf("clearing the provider changed the timeout: %s", cfg.ImageGenerationTimeout)
		}
		if got := cfg.SettingSources["image_generation_url"]; got != "flag -image-generation-url" {
			t.Errorf("url source = %q", got)
		}
	})

	t.Run("layers combine", func(t *testing.T) {
		path := writeConfigFile(t, `{
			"model": "file-model",
			"workspace": "`+workspace+`",
			"image_generation_model": "file-image-model"
		}`)
		cfg := cfgTestParseOK(t, []string{"-task", "draw", "-state-dir", t.TempDir(), "-config", path},
			map[string]string{"ACODE_IMAGE_GENERATION_URL": "https://images.env.test/v1"})
		if cfg.ImageGenerationURL != "https://images.env.test/v1" || cfg.ImageGenerationModel != "file-image-model" {
			t.Fatalf("layered provider = %q/%q", cfg.ImageGenerationURL, cfg.ImageGenerationModel)
		}
		if got := cfg.SettingSources["image_generation_model"]; got != "config file" {
			t.Errorf("model source = %q", got)
		}
	})
}

func TestConfigImageGenerationValidation(t *testing.T) {
	t.Parallel()
	base := cfgTestBaseArgs(t)
	workspace := t.TempDir()

	for name, test := range map[string]struct {
		args []string
		env  map[string]string
		want string
	}{
		"ftp endpoint": {
			[]string{"-image-generation-url", "ftp://images.example.test/v1", "-image-generation-model", "m"},
			nil, "-image-generation-url",
		},
		"endpoint userinfo": {
			[]string{"-image-generation-url", "https://u:p@images.example.test/v1", "-image-generation-model", "m"},
			nil, "-image-generation-url",
		},
		"endpoint query": {
			[]string{"-image-generation-url", "https://images.example.test/v1?a=1", "-image-generation-model", "m"},
			nil, "-image-generation-url",
		},
		"zero timeout":      {[]string{"-image-generation-timeout", "0s"}, nil, "-image-generation-timeout"},
		"long timeout":      {[]string{"-image-generation-timeout", "601s"}, nil, "-image-generation-timeout"},
		"bad env endpoint":  {nil, map[string]string{"ACODE_IMAGE_GENERATION_URL": "javascript:alert(1)"}, "ACODE_IMAGE_GENERATION_URL"},
		"zero env timeout":  {nil, map[string]string{"ACODE_IMAGE_GENERATION_TIMEOUT": "0s"}, "ACODE_IMAGE_GENERATION_TIMEOUT"},
		"long env timeout":  {nil, map[string]string{"ACODE_IMAGE_GENERATION_TIMEOUT": "601s"}, "ACODE_IMAGE_GENERATION_TIMEOUT"},
		"bad env timeout":   {nil, map[string]string{"ACODE_IMAGE_GENERATION_TIMEOUT": "soon"}, "ACODE_IMAGE_GENERATION_TIMEOUT"},
		"endpoint no model": {[]string{"-image-generation-url", "https://images.example.test/v1"}, nil, "model is required"},
		"model no endpoint": {[]string{"-image-generation-model", "m"}, nil, "endpoint is required"},
		"key alone":         {[]string{"-image-generation-key", "orphan-image-secret"}, nil, "endpoint is required"},
		"key without model": {[]string{"-image-generation-url", "https://images.example.test/v1", "-image-generation-key", "orphan-image-secret"}, nil, "model is required"},
	} {
		t.Run(name, func(t *testing.T) {
			err := cfgTestParseErr(t, append(append([]string{}, base...), test.args...), test.env)
			if !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
			if strings.Contains(err.Error(), "orphan-image-secret") {
				t.Fatalf("error leaked the key: %v", err)
			}
		})
	}

	t.Run("key shape error never echoes the key", func(t *testing.T) {
		err := cfgTestParseErr(t, append(base,
			"-image-generation-url", "https://images.example.test/v1",
			"-image-generation-model", "m",
			"-image-generation-key", "sk-secret-\x00-value",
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
			"too long":          strings.Repeat("m", tools.MaxImageModelBytes+1),
		} {
			t.Run(name, func(t *testing.T) {
				err := cfgTestParseErr(t, append(base,
					"-image-generation-url", "https://images.example.test/v1",
					"-image-generation-model", model,
				), nil)
				if !strings.Contains(err.Error(), "image generation model") {
					t.Fatalf("error = %v, want the model rule", err)
				}
			})
		}
	})

	t.Run("clearing only the URL is an incomplete provider", func(t *testing.T) {
		path := writeConfigFile(t, `{
			"model": "file-model",
			"workspace": "`+workspace+`",
			"image_generation_url": "https://images.file.test/v1",
			"image_generation_model": "file-image-model"
		}`)
		err := cfgTestParseErr(t, []string{"-task", "draw", "-state-dir", t.TempDir(), "-config", path,
			"-image-generation-url", ""}, nil)
		if !strings.Contains(err.Error(), "endpoint is required") {
			t.Fatalf("error = %v, want the missing endpoint", err)
		}
	})

	t.Run("file validates shape", func(t *testing.T) {
		path := writeConfigFile(t, `{
			"model": "file-model",
			"workspace": "`+workspace+`",
			"image_generation_url": "ftp://images.example.test/v1"
		}`)
		err := cfgTestParseErr(t, append(cfgTestBaseArgs(t), "-config", path), nil)
		if !strings.Contains(err.Error(), "image_generation_url") || !strings.Contains(err.Error(), path) {
			t.Fatalf("error = %v, want the file key and path", err)
		}
	})

	t.Run("file validates timeout", func(t *testing.T) {
		path := writeConfigFile(t, `{
			"model": "file-model",
			"workspace": "`+workspace+`",
			"image_generation_timeout": "0s"
		}`)
		err := cfgTestParseErr(t, append(cfgTestBaseArgs(t), "-config", path), nil)
		if !strings.Contains(err.Error(), "image_generation_timeout") ||
			!strings.Contains(err.Error(), tools.ImageTimeoutMax.String()) {
			t.Fatalf("error = %v, want the timeout rule", err)
		}
	})

	t.Run("partial file fails startup", func(t *testing.T) {
		path := writeConfigFile(t, `{
			"model": "file-model",
			"workspace": "`+workspace+`",
			"image_generation_model": "file-image-model"
		}`)
		err := cfgTestParseErr(t, append(cfgTestBaseArgs(t), "-config", path), nil)
		if !strings.Contains(err.Error(), "endpoint is required") {
			t.Fatalf("error = %v, want the missing endpoint", err)
		}
	})

	t.Run("invalid environment is reported even when the flag wins", func(t *testing.T) {
		err := cfgTestParseErr(t, append(base,
			"-image-generation-url", "https://images.example.test/v1",
			"-image-generation-model", "m",
		), map[string]string{"ACODE_IMAGE_GENERATION_URL": "ftp://images.bad.test/v1"})
		if !strings.Contains(err.Error(), "ACODE_IMAGE_GENERATION_URL") {
			t.Fatalf("error = %v, want the invalid environment layer", err)
		}
	})
}

func TestUsageListsEveryImageGenerationEnvironmentVariable(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	_, err := parseConfig([]string{"-h"}, cfgTestGetenv(map[string]string{
		"ACODE_IMAGE_GENERATION_KEY": "env-image-secret",
	}), &out)
	if err == nil {
		t.Fatal("-h returned no error")
	}
	help := out.String()
	for _, name := range []string{
		"-image-generation-url",
		"-image-generation-model",
		"-image-generation-key",
		"-image-generation-timeout",
		"ACODE_IMAGE_GENERATION_URL",
		"ACODE_IMAGE_GENERATION_MODEL",
		"ACODE_IMAGE_GENERATION_KEY",
		"ACODE_IMAGE_GENERATION_TIMEOUT",
	} {
		if !strings.Contains(help, name) {
			t.Errorf("-h does not mention %s", name)
		}
	}
	if strings.Contains(help, "env-image-secret") {
		t.Errorf("-h echoed the environment key")
	}
}

func TestToolOptionsCarriesImageGeneration(t *testing.T) {
	t.Parallel()
	cfg := cfgTestParseOK(t, append(cfgTestBaseArgs(t),
		"-image-generation-url", "https://images.example.test/v1/",
		"-image-generation-model", "image-model-1",
		"-image-generation-key", "image-secret",
		"-image-generation-timeout", "90s",
	), nil)
	opts := toolOptions(cfg, "", "")
	if opts.ImageGenerationURL != "https://images.example.test/v1" ||
		opts.ImageGenerationModel != "image-model-1" ||
		opts.ImageGenerationKey != "image-secret" ||
		opts.ImageGenerationTimeout != 90*time.Second {
		t.Fatalf("image generation options = %q/%q/%q/%s",
			opts.ImageGenerationURL, opts.ImageGenerationModel, opts.ImageGenerationKey, opts.ImageGenerationTimeout)
	}
}

func TestTUIEngineSpecCarriesImageGenerationOptions(t *testing.T) {
	t.Parallel()
	cfg := cfgTestParseOK(t, append(cfgTestBaseArgs(t),
		"-image-generation-url", "https://images.example.test/v1/",
		"-image-generation-model", "image-model-1",
		"-image-generation-key", "image-secret",
		"-image-generation-timeout", "90s",
	), nil)
	spec := tuiEngineSpec(cfg, engine.ModeNew, "", "", nil, false)
	if spec.ToolOptions.ImageGenerationURL != "https://images.example.test/v1" ||
		spec.ToolOptions.ImageGenerationModel != "image-model-1" ||
		spec.ToolOptions.ImageGenerationKey != "image-secret" ||
		spec.ToolOptions.ImageGenerationTimeout != 90*time.Second {
		t.Fatalf("TUI image generation options = %q/%q/%q/%s",
			spec.ToolOptions.ImageGenerationURL, spec.ToolOptions.ImageGenerationModel,
			spec.ToolOptions.ImageGenerationKey, spec.ToolOptions.ImageGenerationTimeout)
	}
}

func TestTUIHostSetsImageGenerationSettings(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := dir + "/config.json"
	host := settingsHost(t, path, dir)

	// The URL first leaves a partial provider: the write succeeds and the view
	// warns, because the model can only be entered next.
	if err := host.SetSetting("image_generation_url", "https://images.example.test/v1/"); err != nil {
		t.Fatalf("SetSetting(image_generation_url): %v", err)
	}
	if view := host.Settings(); !strings.Contains(view.Warning, "image generation model is required") {
		t.Fatalf("warning = %q, want the missing model", view.Warning)
	}
	if err := host.SetSetting("image_generation_model", "image-model-1"); err != nil {
		t.Fatalf("SetSetting(image_generation_model): %v", err)
	}
	if err := host.SetSetting("image_generation_key", "image-secret-token"); err != nil {
		t.Fatalf("SetSetting(image_generation_key): %v", err)
	}
	if err := host.SetSetting("image_generation_timeout", "45s"); err != nil {
		t.Fatalf("SetSetting(image_generation_timeout): %v", err)
	}

	loaded, err := loadFileConfig(path, true)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if got := strDeref(loaded.ImageGenerationURL); got != "https://images.example.test/v1" {
		t.Errorf("image_generation_url = %q", got)
	}
	if got := strDeref(loaded.ImageGenerationModel); got != "image-model-1" {
		t.Errorf("image_generation_model = %q", got)
	}
	if got := strDeref(loaded.ImageGenerationKey); got != "image-secret-token" {
		t.Errorf("image_generation_key = %q", got)
	}
	if got := durationDeref(loaded.ImageGenerationTimeout); got != 45*time.Second {
		t.Errorf("image_generation_timeout = %s", got)
	}

	view := host.Settings()
	if view.Warning != "" {
		t.Fatalf("warning = %q, want none for a complete provider", view.Warning)
	}
	secret := fieldByKey(t, view, "image_generation_key")
	if secret.Value != "" || secret.Display != "set" || secret.Kind != tui.SettingSecret {
		t.Fatalf("image_generation_key field = %+v, want a masked saved value", secret)
	}
	if rendered := fmt.Sprintf("%+v", view); strings.Contains(rendered, "image-secret-token") {
		t.Fatalf("settings view exposed the saved secret: %s", rendered)
	}

	// A complete provider with an invalid key is refused and nothing is written.
	if err := host.SetSetting("image_generation_key", "bad\nkey"); err == nil {
		t.Fatal("a control-character key was saved")
	}
	loaded, err = loadFileConfig(path, true)
	if err != nil {
		t.Fatalf("reload after refused key: %v", err)
	}
	if got := strDeref(loaded.ImageGenerationKey); got != "image-secret-token" {
		t.Fatalf("a refused key write changed the saved key to %q", got)
	}

	// Removing the model leaves a partial provider the browser warns about.
	if err := host.ResetSetting("image_generation_model"); err != nil {
		t.Fatalf("ResetSetting(image_generation_model): %v", err)
	}
	if view := host.Settings(); !strings.Contains(view.Warning, "image generation model is required") {
		t.Fatalf("warning after removing the model = %q", view.Warning)
	}
	for _, key := range []string{"image_generation_key", "image_generation_timeout", "image_generation_url"} {
		if err := host.ResetSetting(key); err != nil {
			t.Fatalf("ResetSetting(%s): %v", key, err)
		}
	}
	loaded, err = loadFileConfig(path, true)
	if err != nil {
		t.Fatalf("reload after resets: %v", err)
	}
	if loaded.ImageGenerationURL != nil || loaded.ImageGenerationModel != nil ||
		loaded.ImageGenerationKey != nil || loaded.ImageGenerationTimeout != nil {
		t.Fatalf("config after resetting every image generation key = %+v", loaded)
	}
}
