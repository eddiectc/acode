package render

import (
	"encoding/json/jsontext"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzParseArgs drives the model-supplied trust boundary: every byte the model
// can put in web_render arguments must either be rejected or produce a
// prepared call with bounded fields.
func FuzzParseArgs(f *testing.F) {
	seeds := []string{
		`{}`,
		`{"intent":"x","url":"http://127.0.0.1:8888/"}`,
		`{"intent":"x","url":"http://127.0.0.1:8888/","selectors":[".a"],"styles":["color"],"ax":true}`,
		`{"intent":"x","actions":[{"type":"navigate","url":"http://example.com/"}]}`,
		`{"intent":"x","url":"http://example.com/","actions":[{"type":"click","selector":"#a"}]}`,
		`{"intent":"x","url":"http://example.com/","mode":"screenshot","full_page":true}`,
		`{"intent":"x","url":"http://example.com/","mode":"screenshot","clip":"#a","wait_for":".ready"}`,
		`{"intent":"` + strings.Repeat("a", 300) + `","url":"http://example.com/"}`,
		// The schema's maxLength counts characters, so a legal at-cap non-Latin
		// intent is legal even though it is over the cap in bytes.
		`{"intent":"` + strings.Repeat("測", maxIntentChars) + `","url":"http://example.com/"}`,
		`{"intent":"x","url":"http://example.com/","viewport":{"width":3840,"height":320}}`,
		`{"intent":"x","url":"javascript:alert(1)"}`,
		`{"intent":"x","url":"http://example.com/","selectors":["\u2028\"]"]}`,
	}
	for _, seed := range seeds {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			return
		}
		prepared, err := parseArgs(jsontext.Value(data))
		if err != nil {
			return
		}
		if prepared.intent == "" || !utf8.ValidString(prepared.intent) {
			t.Fatalf("accepted an empty or invalid intent")
		}
		if utf8.RuneCountInString(prepared.intent) > maxIntentChars {
			t.Fatalf("accepted intent of %d characters", utf8.RuneCountInString(prepared.intent))
		}
		if prepared.mode != ModeSnapshot && prepared.mode != ModeScreenshot {
			t.Fatalf("accepted mode %q", prepared.mode)
		}
		if prepared.viewport.Width < minViewportEdge || prepared.viewport.Width > maxViewportEdge ||
			prepared.viewport.Height < minViewportEdge || prepared.viewport.Height > maxViewportEdge {
			t.Fatalf("accepted viewport %+v", prepared.viewport)
		}
		if len(prepared.selectors) > maxSelectors || len(prepared.styles) > maxStyles || len(prepared.actions) > maxActions {
			t.Fatalf("accepted an oversized list")
		}
		if len(prepared.url) > maxURLBytes {
			t.Fatalf("accepted url of %d bytes", len(prepared.url))
		}
		if len(prepared.waitFor) > maxSelectorLen || len(prepared.clip) > maxSelectorLen {
			t.Fatalf("accepted an oversized wait_for or clip")
		}
		if prepared.url != "" {
			parsed, err := url.Parse(prepared.url)
			if err != nil || parsed.User != nil || parsed.Host == "" {
				t.Fatalf("accepted url %q", prepared.url)
			}
			if parsed.Scheme != "http" && parsed.Scheme != "https" {
				t.Fatalf("accepted url scheme %q", parsed.Scheme)
			}
			if strings.ContainsAny(prepared.url, " \t\r\n") {
				t.Fatalf("accepted url with whitespace %q", prepared.url)
			}
		}
		for _, selector := range prepared.selectors {
			if len(selector) > maxSelectorLen {
				t.Fatalf("accepted selector of %d bytes", len(selector))
			}
		}
		for _, style := range prepared.styles {
			if len(style) > maxStyleNameLen {
				t.Fatalf("accepted style name of %d bytes", len(style))
			}
		}
		for _, action := range prepared.actions {
			if action.Text != nil && len(*action.Text) > maxTextBytes {
				t.Fatalf("accepted action text of %d bytes", len(*action.Text))
			}
			if len(action.URL) > maxURLBytes || len(action.Selector) > maxSelectorLen {
				t.Fatalf("accepted an oversized action field")
			}
		}
	})
}
