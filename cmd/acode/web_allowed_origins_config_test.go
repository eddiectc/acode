package main

import (
	"bytes"
	"errors"
	"flag"
	"slices"
	"strings"
	"testing"
)

func TestConfigWebAllowedOriginsPrecedence(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	path := writeConfigFile(t, `{
		"model": "file-model",
		"workspace": "`+workspace+`",
		"web_allowed_origins": ["http://LOCALHOST:8888/", "http://localhost:8888"]
	}`)
	args := []string{"-task", "fetch", "-state-dir", t.TempDir(), "-config", path}

	t.Run("defaults empty", func(t *testing.T) {
		cfg := cfgTestParseOK(t, cfgTestBaseArgs(t), nil)
		if len(cfg.WebAllowedOrigins) != 0 {
			t.Fatalf("WebAllowedOrigins = %v, want the empty default", cfg.WebAllowedOrigins)
		}
	})

	t.Run("file normalizes and deduplicates", func(t *testing.T) {
		cfg := cfgTestParseOK(t, args, nil)
		if want := []string{"http://localhost:8888"}; !slices.Equal(cfg.WebAllowedOrigins, want) {
			t.Fatalf("WebAllowedOrigins = %v, want %v", cfg.WebAllowedOrigins, want)
		}
		if got := cfg.SettingSources["web_allowed_origins"]; got != "config file" {
			t.Errorf("source = %q, want the config file", got)
		}
	})

	t.Run("environment wins", func(t *testing.T) {
		cfg := cfgTestParseOK(t, args, map[string]string{
			"ACODE_WEB_ALLOWED_ORIGINS": "http://127.0.0.1:8888, HTTPS://LOCALHOST:8443/",
		})
		want := []string{"http://127.0.0.1:8888", "https://localhost:8443"}
		if !slices.Equal(cfg.WebAllowedOrigins, want) {
			t.Fatalf("WebAllowedOrigins = %v, want %v", cfg.WebAllowedOrigins, want)
		}
		if got := cfg.SettingSources["web_allowed_origins"]; got != "environment ACODE_WEB_ALLOWED_ORIGINS" {
			t.Errorf("source = %q", got)
		}
	})

	t.Run("flag wins", func(t *testing.T) {
		cfg := cfgTestParseOK(t, append(args, "-web-allowed-origins", "http://127.0.0.1:9999,http://localhost:9999/"),
			map[string]string{"ACODE_WEB_ALLOWED_ORIGINS": "http://127.0.0.1:8888"})
		want := []string{"http://127.0.0.1:9999", "http://localhost:9999"}
		if !slices.Equal(cfg.WebAllowedOrigins, want) {
			t.Fatalf("WebAllowedOrigins = %v, want %v", cfg.WebAllowedOrigins, want)
		}
		if got := cfg.SettingSources["web_allowed_origins"]; got != "flag -web-allowed-origins" {
			t.Errorf("source = %q", got)
		}
	})

	t.Run("empty environment means unset", func(t *testing.T) {
		cfg := cfgTestParseOK(t, args, map[string]string{"ACODE_WEB_ALLOWED_ORIGINS": ""})
		if want := []string{"http://localhost:8888"}; !slices.Equal(cfg.WebAllowedOrigins, want) {
			t.Fatalf("empty environment masked the file layer: %v", cfg.WebAllowedOrigins)
		}
	})

	t.Run("whitespace-only environment means unset", func(t *testing.T) {
		cfg := cfgTestParseOK(t, args, map[string]string{"ACODE_WEB_ALLOWED_ORIGINS": "   "})
		if want := []string{"http://localhost:8888"}; !slices.Equal(cfg.WebAllowedOrigins, want) {
			t.Fatalf("whitespace-only environment masked the file layer: %v", cfg.WebAllowedOrigins)
		}
		if got := cfg.SettingSources["web_allowed_origins"]; got != "config file" {
			t.Errorf("source = %q, want the config file", got)
		}
	})

	t.Run("empty flag clears the file", func(t *testing.T) {
		cfg := cfgTestParseOK(t, append(args, "-web-allowed-origins", ""), nil)
		if len(cfg.WebAllowedOrigins) != 0 {
			t.Fatalf("WebAllowedOrigins = %v, want an explicit empty list", cfg.WebAllowedOrigins)
		}
	})
}

func TestConfigWebAllowedOriginsValidation(t *testing.T) {
	t.Parallel()
	base := cfgTestBaseArgs(t)
	workspace := t.TempDir()

	t.Run("invalid flag", func(t *testing.T) {
		for _, raw := range []string{
			"ftp://example.test",
			"http://example.test/path",
			"http://user@example.test",
			"http://127.0.0.1:8888,,",
		} {
			err := cfgTestParseErr(t, append(base, "-web-allowed-origins", raw), nil)
			if !strings.Contains(err.Error(), "-web-allowed-origins") {
				t.Errorf("%s: error = %v, want the flag source", raw, err)
			}
		}
	})

	t.Run("too many entries", func(t *testing.T) {
		entries := make([]string, 17)
		for i := range entries {
			entries[i] = "http://127.0.0.1:8888"
		}
		err := cfgTestParseErr(t, append(base, "-web-allowed-origins", strings.Join(entries, ",")), nil)
		if !strings.Contains(err.Error(), "exceeds") {
			t.Errorf("error = %v, want the entry cap", err)
		}
	})

	t.Run("invalid environment", func(t *testing.T) {
		err := cfgTestParseErr(t, base, map[string]string{"ACODE_WEB_ALLOWED_ORIGINS": "ftp://example.test"})
		if !strings.Contains(err.Error(), "ACODE_WEB_ALLOWED_ORIGINS") {
			t.Errorf("error = %v, want the environment source", err)
		}
	})

	t.Run("invalid file is reported even when the flag wins", func(t *testing.T) {
		path := writeConfigFile(t, `{
			"model": "file-model",
			"workspace": "`+workspace+`",
			"web_allowed_origins": ["ftp://example.test"]
		}`)
		err := cfgTestParseErr(t, []string{
			"-task", "fetch", "-state-dir", t.TempDir(), "-config", path,
			"-web-allowed-origins", "http://127.0.0.1:8888",
		}, nil)
		if !strings.Contains(err.Error(), "web_allowed_origins") {
			t.Errorf("error = %v, want the invalid file key", err)
		}
	})

	t.Run("crawl4ai rejects a non-empty list", func(t *testing.T) {
		err := cfgTestParseErr(t, append(base,
			"-web-fetch-provider", "crawl4ai",
			"-web-fetch-url", "http://127.0.0.1:11235",
			"-web-allowed-origins", "http://127.0.0.1:8888",
		), nil)
		for _, want := range []string{"web_allowed_origins", "builtin", "per-resource"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error = %v, want %q", err, want)
			}
		}
	})

	t.Run("crawl4ai accepts an empty list", func(t *testing.T) {
		cfg := cfgTestParseOK(t, append(base,
			"-web-fetch-provider", "crawl4ai",
			"-web-fetch-url", "http://127.0.0.1:11235",
			"-web-allowed-origins", "",
		), nil)
		if len(cfg.WebAllowedOrigins) != 0 {
			t.Fatalf("WebAllowedOrigins = %v, want empty", cfg.WebAllowedOrigins)
		}
	})

	t.Run("environment list with crawl4ai is rejected", func(t *testing.T) {
		err := cfgTestParseErr(t, append(base,
			"-web-fetch-provider", "crawl4ai",
			"-web-fetch-url", "http://127.0.0.1:11235",
		), map[string]string{"ACODE_WEB_ALLOWED_ORIGINS": "http://127.0.0.1:8888"})
		if !strings.Contains(err.Error(), "builtin") {
			t.Errorf("error = %v, want the provider constraint", err)
		}
	})
}

func TestToolOptionsCarriesAllowedOrigins(t *testing.T) {
	t.Parallel()
	cfg := cfgTestParseOK(t, append(cfgTestBaseArgs(t), "-web-allowed-origins", "http://127.0.0.1:8888"), nil)
	opts := toolOptions(cfg, "", "")
	if want := []string{"http://127.0.0.1:8888"}; !slices.Equal(opts.WebAllowedOrigins, want) {
		t.Fatalf("WebAllowedOrigins = %v, want %v", opts.WebAllowedOrigins, want)
	}
}

func TestConfigWebAllowedOriginsHelp(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	_, err := parseConfig([]string{"-h"}, cfgTestGetenv(nil), &out)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("parseConfig(-h) error = %v, want flag.ErrHelp", err)
	}
	help := out.String()
	for _, want := range []string{
		"-web-allowed-origins origins",
		"ACODE_WEB_ALLOWED_ORIGINS",
		"empty keeps the refusal",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("help missing %q:\n%s", want, help)
		}
	}
}
