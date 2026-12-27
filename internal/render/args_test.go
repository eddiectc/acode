package render

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseArgsDefaults(t *testing.T) {
	prepared, err := parseArgs(jsontext.Value(`{"intent":"x","url":"http://example.com/a?b=1#c"}`))
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if prepared.mode != ModeSnapshot {
		t.Errorf("mode = %q", prepared.mode)
	}
	if prepared.viewport.Width != 1440 || prepared.viewport.Height != 900 {
		t.Errorf("viewport = %+v", prepared.viewport)
	}
	if len(prepared.styles) != 0 {
		t.Errorf("styles = %v", prepared.styles)
	}
	if got := styleSet(nil); len(got) != len(defaultStyles) || got[0] != "display" {
		t.Errorf("default styles = %v", got)
	}
}

func TestParseArgsSelectorsAreData(t *testing.T) {
	selector := `x")};alert(1);//`
	raw, err := jsonData(map[string]any{"intent": "x", "url": "http://example.com/", "selectors": []string{selector}})
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := parseArgs(raw)
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if prepared.selectors[0] != selector {
		t.Errorf("selector = %q", prepared.selectors[0])
	}
	// The script embeds the selector as a JSON string, so the quote is
	// escaped rather than terminating the string.
	encoded := jsData(prepared.selectors)
	if !strings.Contains(encoded, `\"`) {
		t.Errorf("selector was not JSON-encoded: %s", encoded)
	}
	if !strings.Contains(jsData("\u2028"), `\u2028`) {
		t.Errorf("U+2028 was not escaped for a script literal")
	}
}

func TestValidateTargetURL(t *testing.T) {
	for _, raw := range []string{
		"http://example.com/",
		"https://example.com:8443/a?b=1#c",
		"http://127.0.0.1:8888/dashboard",
	} {
		if _, err := validateTargetURL(raw); err != nil {
			t.Errorf("validateTargetURL(%q) = %v", raw, err)
		}
	}
	for _, raw := range []string{
		"", "ftp://example.com/", "javascript:alert(1)", "data:text/html,x",
		"file:///etc/passwd", "http://u:p@example.com/", "http:///nohost",
		"http://example.com/a b", "http://example.com/\x00",
	} {
		if _, err := validateTargetURL(raw); err == nil {
			t.Errorf("validateTargetURL(%q) accepted an invalid URL", raw)
		}
	}
}

func TestValidateEndpointURL(t *testing.T) {
	valid := []string{
		"ws://127.0.0.1:9222",
		"wss://example.com/devtools/browser/abc",
		"http://127.0.0.1:9222",
		"https://cdp.example.com",
	}
	for _, raw := range valid {
		if _, err := ValidateEndpointURL(raw); err != nil {
			t.Errorf("ValidateEndpointURL(%q) = %v", raw, err)
		}
	}
	invalid := []string{
		"ftp://example.com/", "http://example.com/path", "http://example.com/?a=1",
		"http://example.com/#f", "ws://user:pass@example.com/", "not a url", "",
	}
	for _, raw := range invalid {
		if _, err := ValidateEndpointURL(raw); err == nil {
			t.Errorf("ValidateEndpointURL(%q) accepted an invalid endpoint", raw)
		}
	}
}

func TestConfigNormalized(t *testing.T) {
	cfg, err := Config{URL: "ws://127.0.0.1:9222/", AllowedOrigins: []string{"http://127.0.0.1:8888"}}.Normalized()
	if err != nil {
		t.Fatalf("Normalized: %v", err)
	}
	if cfg.Timeout != DefaultTimeout {
		t.Errorf("timeout = %s", cfg.Timeout)
	}
	if cfg.AllowedOrigins[0] != "http://127.0.0.1:8888" {
		t.Errorf("origins = %v", cfg.AllowedOrigins)
	}
	if _, err := (Config{Timeout: MaxTimeout + time.Second}).Normalized(); err == nil {
		t.Error("an oversized timeout was accepted")
	}
	if _, err := (Config{Key: "bad\nkey"}).Normalized(); err == nil {
		t.Error("a control character in the key was accepted")
	}
	if _, err := (Config{AllowedOrigins: []string{"http://example.com/path"}}).Normalized(); err == nil {
		t.Error("an origin with a path was accepted")
	}
}

func TestNormalizedOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"http://127.0.0.1:8888/x":   "http://127.0.0.1:8888",
		"http://LOCALHOST/x":        "http://localhost:80",
		"https://example.com/a?b=1": "https://example.com:443",
	} {
		got, err := normalizedOrigin(raw)
		if err != nil {
			t.Fatalf("normalizedOrigin(%q): %v", raw, err)
		}
		if got != want {
			t.Errorf("normalizedOrigin(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestValidateIntentCountsCharacters(t *testing.T) {
	// The recorded schema caps intent at 200 characters. Counting bytes would
	// refuse a legal non-Latin intent of the same length.
	if err := validateIntent(strings.Repeat("測", maxIntentChars)); err != nil {
		t.Errorf("%d characters rejected: %v", maxIntentChars, err)
	}
	if err := validateIntent(strings.Repeat("測", maxIntentChars+1)); err == nil {
		t.Errorf("%d characters accepted", maxIntentChars+1)
	}
	if err := validateIntent("two\nlines"); err == nil {
		t.Error("a control character was accepted")
	}
}

func TestStylesWithoutSelectorsAreAccepted(t *testing.T) {
	// The recorded schema allows styles on their own and is the only surface the
	// model sees, so the decoder must not refuse them. With no selector, no
	// match reports them.
	prepared, err := parseArgs(jsontext.Value(`{"intent":"x","url":"http://example.com/","styles":["color"]}`))
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	if len(prepared.selectors) != 0 || len(prepared.styles) != 1 {
		t.Errorf("prepared = %+v", prepared)
	}
}

func TestStyleSetCopiesTheDefault(t *testing.T) {
	// styleSet hands the caller a slice it may mutate; returning the package
	// value would let one call corrupt every later measurement.
	original := slices.Clone(defaultStyles)
	first := styleSet(nil)
	if len(first) == 0 {
		t.Fatal("the default style set is empty")
	}
	first[0] = "mutated"
	second := styleSet(nil)
	if second[0] != original[0] || defaultStyles[0] != original[0] {
		t.Fatalf("styleSet returned an aliased default set: %q / package %q, want %q", second[0], defaultStyles[0], original[0])
	}
}

func TestValidateStyles(t *testing.T) {
	if _, err := validateStyles([]string{"display", "margin-top", "--brand"}); err != nil {
		t.Errorf("valid styles rejected: %v", err)
	}
	for _, raw := range [][]string{{""}, {"font size"}, {"color;x"}, {"UPPER"}} {
		if _, err := validateStyles(raw); err == nil {
			t.Errorf("validateStyles(%v) accepted an invalid name", raw)
		}
	}
}

func jsonData(value any) (jsontext.Value, error) {
	encoded, err := jsonv2.Marshal(value)
	if err != nil {
		return nil, err
	}
	return jsontext.Value(encoded), nil
}
