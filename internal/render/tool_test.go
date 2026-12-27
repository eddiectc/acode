package render

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/eddiectc/aharness/tools"
)

const (
	fakePageURL = "http://127.0.0.1:8080/"
	fakeNextURL = "http://127.0.0.1:8080/next"
)

// fakeNormalizer stands in for the registry image path.
func fakeNormalizer(_ string, src []byte) (tools.Image, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(src))
	if err != nil {
		return tools.Image{}, err
	}
	sum := sha256.Sum256(src)
	return tools.Image{
		MediaType: "image/png",
		Data:      src,
		Width:     cfg.Width,
		Height:    cfg.Height,
		SHA256:    hex.EncodeToString(sum[:]),
	}, nil
}

// newToolFor starts one tool against the fake browser.
func newToolFor(t *testing.T, f *fakeCDP, timeout time.Duration) *Tool {
	t.Helper()
	tool, err := New(Config{
		URL:            f.endpoint(),
		Timeout:        timeout,
		AllowedOrigins: []string{"http://127.0.0.1:8080"},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	tool.idle = 0
	tool.clickGrace = 10 * time.Millisecond
	tool.waitPoll = 5 * time.Millisecond
	tool.SetImageNormalizer(fakeNormalizer)
	return tool
}

// callTool executes one raw argument document.
func callTool(t *testing.T, tool *Tool, raw string) tools.Result {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	return tool.Run(ctx, tools.Call{}, jsontext.Value(raw))
}

// measurement builds the scripted measurement JSON.
func measurement(t *testing.T, groups ...map[string]any) string {
	t.Helper()
	encoded, err := jsonv2.Marshal(map[string]any{
		"title":    "Fake page",
		"ready":    "complete",
		"viewport": map[string]any{"w": 1440, "h": 900},
		"document": map[string]any{"w": 1440, "h": 2000},
		"groups":   groups,
		"errors":   []any{},
	})
	if err != nil {
		t.Fatalf("marshal measurement: %v", err)
	}
	return string(encoded)
}

func TestSnapshotFormatsMeasurement(t *testing.T) {
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.measure = measurement(t, map[string]any{
			"selector": ".card",
			"count":    2,
			"items": []any{map[string]any{
				"label":   "div#a.card",
				"rect":    map[string]any{"x": 1.4, "y": 2.6, "w": 30, "h": 40},
				"visible": true,
				"styles":  map[string]any{"display": "flex"},
				"text":    "one",
			}},
		})
		s.ax = []axNode{
			{NodeID: "1", Role: axValue{Type: "role", Value: "RootWebArea"}, ChildIDs: []string{"2"}},
			{NodeID: "2", Role: axValue{Type: "role", Value: "heading"}, Name: axValue{Type: "computedString", Value: "Title"}, Properties: []axProperty{{Name: "level", Value: axValue{Type: "integer", Value: float64(1)}}}},
		}
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{
		"intent":"measure the card",
		"url":"`+fakePageURL+`",
		"selectors":[".card"],
		"styles":["display"],
		"ax":true
	}`)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	for _, want := range []string{
		"url: " + fakePageURL,
		"title: Fake page",
		"viewport: 1440x900",
		"document: 1440x2000",
		`selector ".card": 2 matches (showing 1)`,
		"[0] div#a.card  rect=1,3 30x40 visible=yes  display=flex  text=\"one\"",
		`heading name="Title" level=1`,
	} {
		if !strings.Contains(result.Output, want) {
			t.Errorf("output missing %q:\n%s", want, result.Output)
		}
	}
	var details struct {
		FinalURL string `json:"final_url"`
		Mode     string `json:"mode"`
	}
	if err := jsonv2.Unmarshal(result.Details, &details); err != nil {
		t.Fatalf("details: %v", err)
	}
	if details.FinalURL != fakePageURL || details.Mode != "snapshot" {
		t.Errorf("details = %+v", details)
	}
	if f.count("Emulation.setDeviceMetricsOverride") != 1 || f.count("Emulation.setEmulatedMedia") != 1 {
		t.Errorf("viewport and media were not applied")
	}
}

// surrogateMeasurement is scripted measurement JSON that holds JSON escapes a
// Go string cannot carry: an unpaired surrogate in the title, a label, a style
// value, and the text, beside a valid pair that must survive.
const surrogateMeasurement = `{
	"title": "t\ud800",
	"ready": "complete",
	"viewport": {"w": 1440, "h": 900},
	"document": {"w": 1440, "h": 2000},
	"groups": [{
		"selector": ".card",
		"count": 1,
		"items": [{
			"label": "div\udc00#card",
			"rect": {"x": 1, "y": 2, "w": 30, "h": 40},
			"visible": true,
			"styles": {"display": "fle\ud800x"},
			"text": "smile \ud83d\ude00 lone \ud800"
		}]
	}],
	"errors": []
}`

func TestSnapshotManglesASurrogateThePageCannotEncode(t *testing.T) {
	// A JavaScript string slice at a cap, or the page itself, can leave a lone
	// surrogate in a measured value. It is one character in one field, so it
	// becomes U+FFFD instead of failing the whole snapshot.
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.measure = surrogateMeasurement
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{"intent":"x","url":"`+fakePageURL+`","selectors":[".card"],"styles":["display"]}`)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	if !utf8.ValidString(result.Output) {
		t.Errorf("output is not valid UTF-8:\n%q", result.Output)
	}
	for _, want := range []string{
		"title: t\uFFFD",
		"div\uFFFD#card",
		"display=fle\uFFFDx",
		"smile \U0001F600",
		"lone \uFFFD",
	} {
		if !strings.Contains(result.Output, want) {
			t.Errorf("output missing %q:\n%s", want, result.Output)
		}
	}
}

func TestSnapshotManglesASurrogateInTheAccessibilityTree(t *testing.T) {
	// The tree is decoded from the engine's own JSON, not from a value Go built,
	// so a name a page set to a lone surrogate reaches the decoder verbatim.
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.measure = measurement(t)
		s.axRaw = `{"nodes":[
			{"nodeId":"1","role":{"type":"role","value":"RootWebArea"},"childIds":["2"]},
			{"nodeId":"2","role":{"type":"role","value":"heading"},
			 "name":{"type":"computedString","value":"T\ud800itle"},"childIds":[]}
		]}`
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{"intent":"x","url":"`+fakePageURL+`","ax":true}`)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	if !utf8.ValidString(result.Output) {
		t.Errorf("output is not valid UTF-8:\n%q", result.Output)
	}
	if want := "name=\"T\uFFFDitle\""; !strings.Contains(result.Output, want) {
		t.Errorf("output missing %q:\n%s", want, result.Output)
	}
}

func TestSnapshotManglesASurrogateInTheLocation(t *testing.T) {
	// location.href is read through the evaluate envelope, and its value is the
	// page's own string. The location is reported and checked, so a surrogate in
	// it must reach the allowlist check mangled rather than fail every read.
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.urlRaw = `"http://127.0.0.1:8080/a\ud800b"`
		s.measure = measurement(t)
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{"intent":"x","url":"`+fakePageURL+`"}`)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	if want := "url: http://127.0.0.1:8080/a\uFFFDb"; !strings.Contains(result.Output, want) {
		t.Errorf("output missing %q:\n%s", want, result.Output)
	}
}

func TestASurrogateInTheFrameTreeDoesNotFailTheCall(t *testing.T) {
	// getFrameTree answers with the whole frame object, including the document
	// URL the page influences, while the tool reads only its id. One character in
	// a field nothing reads must not fail the setup, and the id must still be
	// adopted: the navigation below completes only on a main-frame lifecycle load.
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.measure = measurement(t)
		s.frameRaw = `{"frameTree":{"frame":{"id":"frame-1","url":"http://127.0.0.1:8080/a\ud800b"}}}`
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{"intent":"x","url":"`+fakePageURL+`","actions":[{"type":"navigate","url":"`+fakeNextURL+`"}]}`)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	var details struct {
		FinalURL string `json:"final_url"`
	}
	if err := jsonv2.Unmarshal(result.Details, &details); err != nil {
		t.Fatalf("details: %v", err)
	}
	if details.FinalURL != fakeNextURL {
		t.Errorf("final_url = %q, want %q", details.FinalURL, fakeNextURL)
	}
}

func TestDecodeEngineJSONManglesWhatAStringCannotCarry(t *testing.T) {
	// The rule the two snapshot tests rely on, stated once: a page string that is
	// not valid Unicode is mangled to U+FFFD, never refused, and a valid pair
	// survives.
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"lone high surrogate", `"a\ud800b"`, "a\uFFFDb"},
		{"lone low surrogate", `"a\udc00b"`, "a\uFFFDb"},
		{"valid pair", `"a\ud83d\ude00b"`, "a\U0001F600b"},
		{"invalid bytes", "\"a\xed\xa0\x80b\"", "a\uFFFD\uFFFD\uFFFDb"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var got string
			if err := decodeEngineJSON([]byte(test.in), &got); err != nil {
				t.Fatalf("decode %q: %v", test.in, err)
			}
			if got != test.want {
				t.Errorf("decode %q = %q, want %q", test.in, got, test.want)
			}
		})
	}
}

func TestAccessibilityFieldsAreSanitizedAndCapped(t *testing.T) {
	// Roles, names, and property values are engine- and page-controlled. A
	// newline would forge a snapshot line, and a long value would escape the
	// per-field caps limits.md records.
	longName := strings.Repeat("r", maxAXNameBytes+64)
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.measure = measurement(t)
		s.ax = []axNode{
			{NodeID: "1", Role: axValue{Type: "role", Value: "RootWebArea"}, ChildIDs: []string{"2"}},
			{
				NodeID: "2",
				Role:   axValue{Type: "role", Value: "button\nfake: page title"},
				Name:   axValue{Type: "computedString", Value: longName},
				Properties: []axProperty{{
					Name:  "checked",
					Value: axValue{Type: "tristate", Value: "true\nforged line"},
				}},
			},
		}
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{"intent":"x","url":"`+fakePageURL+`","ax":true}`)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	for _, line := range strings.Split(result.Output, "\n") {
		if strings.HasPrefix(line, "fake: page title") || strings.HasPrefix(line, "forged line") {
			t.Errorf("a page-controlled value forged its own line: %q", line)
		}
	}
	for _, want := range []string{"button fake: page title", "checked=true forged line"} {
		if !strings.Contains(result.Output, want) {
			t.Errorf("output missing the sanitized value %q:\n%s", want, result.Output)
		}
	}
	if strings.Contains(result.Output, longName) {
		t.Error("the accessibility name was not capped")
	}
}

func TestAccessibilityWalkIsBoundedByVisitedNodes(t *testing.T) {
	// A chain of skipped wrappers prints nothing, so the printed-node cap cannot
	// stop the walk and the depth guard never fires. The visit count bounds it.
	const chain = maxAXVisited * 2
	nodes := make([]axNode, 0, chain+1)
	nodes = append(nodes, axNode{NodeID: "0", Role: axValue{Value: "RootWebArea"}, ChildIDs: []string{"1"}})
	for index := 1; index <= chain; index++ {
		node := axNode{NodeID: fmt.Sprintf("%d", index), Role: axValue{Value: "generic"}}
		if index < chain {
			node.ChildIDs = []string{fmt.Sprintf("%d", index+1)}
		}
		nodes = append(nodes, node)
	}
	var builder lineBuilder
	formatAccessibility(&builder, nodes)
	output := builder.String()
	if !strings.Contains(output, "visited nodes") {
		t.Errorf("the walk was not bounded:\n%s", output)
	}
	if !strings.Contains(output, "RootWebArea") {
		t.Errorf("the root was not printed:\n%s", output)
	}
}

func TestFailureMessageIsCapped(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", maxErrorBytes+256)
	for name, err := range map[string]error{
		"fetch_failed": errors.New(long),
		"invalid_args": invalidArgs("%s", long),
	} {
		result := failureFrom(err, 0)
		if len(result.Error) > maxErrorBytes {
			t.Errorf("%s message is %d bytes, limit %d", name, len(result.Error), maxErrorBytes)
		}
	}
}

func TestFinalURLIsCapped(t *testing.T) {
	// location.href is page-controlled, so a script can make it arbitrarily
	// long. Both the caption line and details.final_url carry a capped copy in
	// either mode.
	longURL := fakePageURL + "?" + strings.Repeat("a", maxURLBytes+512)
	var shot bytes.Buffer
	if err := png.Encode(&shot, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		args string
	}{
		{"snapshot", `{"intent":"x","url":"` + fakePageURL + `"}`},
		{"screenshot", `{"intent":"x","url":"` + fakePageURL + `","mode":"screenshot"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeCDP(t)
			f.setState(func(s *fakeState) {
				s.url = longURL
				s.ignoreNavigateURL = true
				s.measure = measurement(t)
				s.screenshot = shot.Bytes()
			})
			tool := newToolFor(t, f, 5*time.Second)
			result := callTool(t, tool, tc.args)
			if !result.OK {
				t.Fatalf("result = %+v", result)
			}
			var details struct {
				FinalURL string `json:"final_url"`
			}
			if err := jsonv2.Unmarshal(result.Details, &details); err != nil {
				t.Fatalf("details: %v", err)
			}
			if len(details.FinalURL) > maxURLBytes {
				t.Errorf("details.final_url is %d bytes, limit %d", len(details.FinalURL), maxURLBytes)
			}
			for _, line := range strings.Split(result.Output, "\n") {
				if strings.HasPrefix(line, "url: ") && len(line) > len("url: ")+maxURLBytes {
					t.Errorf("caption URL line is %d bytes, limit %d", len(line)-len("url: "), maxURLBytes)
				}
			}
		})
	}
}

func TestClickWaitsForTheNewDocument(t *testing.T) {
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.navigateOnClick = fakeNextURL
		s.measure = measurement(t)
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{
		"intent":"follow the link",
		"url":"`+fakePageURL+`",
		"actions":[{"type":"click","selector":"#next"}],
		"selectors":["#out"]
	}`)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(result.Output, "url: "+fakeNextURL) {
		t.Errorf("final_url did not follow the click:\n%s", result.Output)
	}

	// Ordering is measured from the click itself, not from the initial load: a
	// test keyed on Page.navigate would pass even with the click wait removed.
	commands := f.recorded()
	clickIndex, measureIndex := -1, -1
	for index, command := range commands {
		switch {
		case command.Method == "Input.dispatchMouseEvent" && bytes.Contains(command.Params, []byte(`"mouseReleased"`)):
			clickIndex = index
		case command.Method == "Runtime.evaluate" && bytes.Contains(command.Params, []byte("web_render:measure")):
			measureIndex = index
		}
	}
	if clickIndex < 0 {
		t.Fatal("no click was dispatched")
	}
	if measureIndex < 0 {
		t.Fatal("no measurement ran")
	}
	if measureIndex < clickIndex {
		t.Errorf("measurement at %d ran before the click at %d", measureIndex, clickIndex)
	}
	if got := f.documentURL(); got != fakeNextURL {
		t.Errorf("document = %q, want the clicked target", got)
	}
}

func TestClickNavigationWithoutALoadEventIsStillAwaited(t *testing.T) {
	// A handler can move the document without the engine reporting a load
	// start inside the settle window. The URL comparison must still await the
	// new document: with no load event arriving, the call reaches its deadline
	// instead of measuring a page that is still navigating.
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.navigateOnClick = fakeNextURL
		s.silentClickNavigation = true
		s.measure = measurement(t)
	})
	tool := newToolFor(t, f, 100*time.Millisecond)
	result := callTool(t, tool, `{
		"intent":"click",
		"url":"`+fakePageURL+`",
		"actions":[{"type":"click","selector":"#next"}]
	}`)
	if result.Code != tools.CodeTimeout || !result.TimedOut {
		t.Fatalf("result = %+v, want a timeout awaiting the moved document", result)
	}
	if got := f.documentURL(); got != fakeNextURL {
		t.Fatalf("document = %q, want the silently moved target", got)
	}
	if got := f.count("Page.navigate"); got != 1 {
		t.Errorf("Page.navigate calls = %d, want only the initial load", got)
	}
	// The capture must not run while the moved document is unloaded. Without
	// the location comparison the tool returns to measure immediately.
	commands := f.recorded()
	clickIndex := -1
	for index, command := range commands {
		if command.Method == "Input.dispatchMouseEvent" && bytes.Contains(command.Params, []byte(`"mouseReleased"`)) {
			clickIndex = index
		}
	}
	if clickIndex < 0 {
		t.Fatal("no click was dispatched")
	}
	for _, command := range commands[clickIndex:] {
		if command.Method == "Runtime.evaluate" && bytes.Contains(command.Params, []byte("web_render:measure")) {
			t.Fatal("measurement ran before the moved document loaded")
		}
	}
}

func TestClickNavigationOnAReattachedSessionIsAwaited(t *testing.T) {
	// An engine may attach a fresh CDP session to the page after a navigation
	// and deliver the new document's load there. The wait must follow the
	// target, not the session the click started on.
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.navigateOnClick = fakeNextURL
		s.rotateSessionOnClick = true
		s.measure = measurement(t)
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{
		"intent":"follow the link",
		"url":"`+fakePageURL+`",
		"actions":[{"type":"click","selector":"#next"}],
		"selectors":["#out"]
	}`)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(result.Output, "url: "+fakeNextURL) {
		t.Errorf("the re-attached document was not observed:\n%s", result.Output)
	}
	// The tool re-enables the domains it needs on the adopted session.
	commands := f.recorded()
	enabled := false
	for _, command := range commands {
		if command.Method == "Page.enable" && command.Session == "session-2" {
			enabled = true
		}
	}
	if !enabled {
		t.Errorf("Page.enable was not sent to the adopted session: %+v", commands)
	}
}

func TestInitialAttachAnnouncementIsNotAdopted(t *testing.T) {
	// An auto-attaching engine announces the session it bound to the page
	// target, and the announcement can arrive while the tool is still recording
	// the attach reply. It names the session the tool already commands, so
	// nothing is adopted and the run is unaffected.
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.measure = measurement(t)
		s.announceAttach = "session-1"
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{
		"intent":"measure the page",
		"url":"`+fakePageURL+`",
		"selectors":["#out"]
	}`)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	if got := f.count("Page.enable"); got != 1 {
		t.Errorf("Page.enable calls = %d, want the single binding", got)
	}
}

func TestSessionAnnouncedAtAttachIsAdopted(t *testing.T) {
	// The same announcement can name a different session when the engine
	// re-attaches the target. The next command must reach the adopted session,
	// not the one the attach reply named.
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.measure = measurement(t)
		s.announceAttach = "session-2"
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{
		"intent":"measure the page",
		"url":"`+fakePageURL+`",
		"selectors":["#out"]
	}`)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	navigated := false
	for _, command := range f.recorded() {
		if command.Method == "Page.navigate" {
			navigated = true
			if command.Session != "session-2" {
				t.Errorf("Page.navigate used session %q, want the adopted session", command.Session)
			}
		}
	}
	if !navigated {
		t.Fatal("no navigation ran")
	}
}

func TestSessionAnnouncedBeforeTheAttachReplyIsAdopted(t *testing.T) {
	// The announcement can reach the read loop before the attach reply names the
	// session, while the client still knows no target. The client attaches one
	// target, so the announcement belongs to it and must be kept for adoption
	// rather than dropped as unmatched.
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.measure = measurement(t)
		s.announceAttach = "session-2"
		s.announceAttachFirst = true
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{
		"intent":"measure the page",
		"url":"`+fakePageURL+`",
		"selectors":["#out"]
	}`)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	navigated := false
	for _, command := range f.recorded() {
		if command.Method != "Page.navigate" {
			continue
		}
		navigated = true
		if command.Session != "session-2" {
			t.Errorf("Page.navigate used session %q, want the announced session", command.Session)
		}
	}
	if !navigated {
		t.Fatal("no navigation ran")
	}
}

func TestSnapshotOutputStaysWithinTheCap(t *testing.T) {
	// The truncation marker is part of the result, so a capped snapshot must
	// still be at most MaxSnapshotBytes, as limits.md states.
	items := make([]any, 0, 200)
	for range 200 {
		items = append(items, map[string]any{
			"label":   strings.Repeat("l", maxLabelBytes),
			"rect":    map[string]any{"x": 0, "y": 0, "w": 1, "h": 1},
			"visible": true,
			"text":    strings.Repeat("t", maxElementTextBytes),
		})
	}
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.measure = measurement(t, map[string]any{"selector": "#big", "count": len(items), "items": items})
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{"intent":"x","url":"`+fakePageURL+`","selectors":["#big"]}`)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	if !result.Truncated || !strings.Contains(result.Output, "truncated: snapshot exceeded") {
		t.Fatalf("snapshot was not truncated (%d bytes)", len(result.Output))
	}
	if len(result.Output) > MaxSnapshotBytes {
		t.Errorf("snapshot is %d bytes, limit %d", len(result.Output), MaxSnapshotBytes)
	}
}

func TestScreenshotCaptionReportsTheMeasuredViewport(t *testing.T) {
	// An engine can clamp the emulated viewport. The caption reports what was
	// measured, not what was requested, so the two cannot disagree silently.
	var shot bytes.Buffer
	if err := png.Encode(&shot, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.screenshot = shot.Bytes()
		s.viewWidth = 1000
		s.viewHeight = 700
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{"intent":"x","url":"`+fakePageURL+`","mode":"screenshot","viewport":{"width":800,"height":600}}`)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(result.Output, "viewport: 1000x700") {
		t.Errorf("caption did not report the measured viewport:\n%s", result.Output)
	}
}

func TestScreenshotFallsBackWhenLayoutMetricsAreUnavailable(t *testing.T) {
	// A viewport or clip capture does not need the layout metrics; only the
	// caption does, so an engine without the command still captures and the
	// caption names the requested size.
	var shot bytes.Buffer
	if err := png.Encode(&shot, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.screenshot = shot.Bytes()
		s.failLayoutMetrics = true
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{"intent":"x","url":"`+fakePageURL+`","mode":"screenshot","viewport":{"width":800,"height":600}}`)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(result.Output, "viewport: 800x600") {
		t.Errorf("caption did not fall back to the request:\n%s", result.Output)
	}
}

func TestPopupOnAnUnlistedOriginIsNotNamed(t *testing.T) {
	f := newFakeCDP(t)
	popup := targetInfo{TargetID: "popup-2", Type: "page", URL: "http://127.0.0.1:9999/popup", OpenerID: "target-1"}
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.popupOnClick = &popup
		s.measure = measurement(t)
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{
		"intent":"open a popup",
		"url":"`+fakePageURL+`",
		"actions":[{"type":"click","selector":"#pop"}]
	}`)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	if strings.Contains(result.Output, "127.0.0.1:9999") || strings.Contains(string(result.Details), "127.0.0.1:9999") {
		t.Fatalf("an unlisted popup URL was reported:\n%s\n%s", result.Output, result.Details)
	}
	if !strings.Contains(result.Output, "outside web_allowed_origins") {
		t.Errorf("popup denial not reported:\n%s", result.Output)
	}
	var details struct {
		PopupOpened bool   `json:"popup_opened"`
		PopupDenied bool   `json:"popup_denied"`
		PopupURL    string `json:"popup_url"`
	}
	if err := jsonv2.Unmarshal(result.Details, &details); err != nil {
		t.Fatalf("details: %v", err)
	}
	if !details.PopupOpened || !details.PopupDenied || details.PopupURL != "" {
		t.Errorf("details = %+v", details)
	}
}

func TestDocumentThatLeavesTheAllowlistDuringMeasurementIsDenied(t *testing.T) {
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.navigateOnMeasure = "http://127.0.0.1:9999/"
		s.measure = measurement(t, map[string]any{
			"selector": ".card",
			"count":    1,
			"items":    []any{map[string]any{"label": "div#a", "rect": map[string]any{"x": 0, "y": 0, "w": 1, "h": 1}}},
		})
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{"intent":"measure","url":"`+fakePageURL+`","selectors":[".card"]}`)
	if result.Code != tools.CodePermissionDenied {
		t.Fatalf("code = %s, want permission_denied (%s)", result.Code, result.Error)
	}
	if result.Output != "" {
		t.Errorf("a denied measurement returned text: %q", result.Output)
	}
}

func TestNonHTTPSDocumentIsATransportFailure(t *testing.T) {
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = "about:blank"
		s.ignoreNavigateURL = true
		s.measure = measurement(t)
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{"intent":"measure","actions":[{"type":"navigate","url":"`+fakePageURL+`"}],"selectors":[".card"]}`)
	// The fake answers the navigate but reports about:blank as the document.
	if result.Code != tools.CodeFetchFailed {
		t.Fatalf("code = %s, want fetch_failed (%s)", result.Code, result.Error)
	}
	if strings.Contains(result.Error, "web_allowed_origins") {
		t.Errorf("a non-http document was reported as a policy denial: %q", result.Error)
	}
}

func TestPopupIsReportedAndClosed(t *testing.T) {
	f := newFakeCDP(t)
	popup := targetInfo{TargetID: "popup-1", Type: "page", URL: "http://127.0.0.1:8080/popup", OpenerID: "target-1"}
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.popupOnClick = &popup
		s.measure = measurement(t)
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{
		"intent":"open the popup",
		"url":"`+fakePageURL+`",
		"actions":[{"type":"click","selector":"#pop"}]
	}`)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(result.Output, "popup: http://127.0.0.1:8080/popup (opened, not followed)") {
		t.Errorf("popup was not reported:\n%s", result.Output)
	}
	if got := f.count("Target.attachToTarget"); got != 1 {
		t.Errorf("attachToTarget calls = %d, want 1 (the popup must not be attached)", got)
	}
	if got := f.count("Target.closeTarget"); got != 1 {
		t.Errorf("closeTarget calls = %d, want 1", got)
	}
	if !strings.Contains(result.Output, "url: "+fakePageURL) {
		t.Errorf("popup replaced the document:\n%s", result.Output)
	}
}

func TestOriginIsDeniedBeforeConnecting(t *testing.T) {
	f := newFakeCDP(t)
	tool := newToolFor(t, f, 5*time.Second)
	for name, raw := range map[string]string{
		"top-level url":   `{"intent":"x","url":"http://127.0.0.1:9999/"}`,
		"navigate action": `{"intent":"x","actions":[{"type":"navigate","url":"http://127.0.0.1:9999/"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			result := callTool(t, tool, raw)
			if result.Code != tools.CodePermissionDenied {
				t.Fatalf("code = %s, want permission_denied (%s)", result.Code, result.Error)
			}
		})
	}
	if got := len(f.recorded()); got != 0 {
		t.Errorf("commands = %d, want 0 (denial happens before the sidecar is contacted)", got)
	}
}

func TestClickedNavigationOutsideTheAllowlistIsDenied(t *testing.T) {
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.navigateOnClick = "http://127.0.0.1:9999/"
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{
		"intent":"escape",
		"url":"`+fakePageURL+`",
		"actions":[{"type":"click","selector":"#next"}]
	}`)
	if result.Code != tools.CodePermissionDenied {
		t.Fatalf("code = %s, want permission_denied (%s)", result.Code, result.Error)
	}
	if f.count("Runtime.evaluate") > 0 {
		for _, command := range f.recorded() {
			if command.Method == "Runtime.evaluate" && bytes.Contains(command.Params, []byte("web_render:measure")) {
				t.Errorf("a denied document was measured")
			}
		}
	}
}

func TestUnavailableWithoutAnEndpoint(t *testing.T) {
	tool, err := New(Config{AllowedOrigins: []string{fakePageURL}})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	result := callTool(t, tool, `{"intent":"x","url":"`+fakePageURL+`"}`)
	if result.Code != tools.CodeUnavailable {
		t.Fatalf("code = %s, want unavailable", result.Code)
	}
	if !strings.Contains(result.Error, "web_render_url") {
		t.Errorf("error does not name the config key: %q", result.Error)
	}
}

func TestInvalidArguments(t *testing.T) {
	f := newFakeCDP(t)
	tool := newToolFor(t, f, 5*time.Second)
	longSelectors := `[` + strings.TrimSuffix(strings.Repeat(`"a",`, 33), ",") + `]`
	cases := map[string]string{
		// The url is valid so this case fails only on the missing intent; with
		// `{}` it would still pass if validateIntent were deleted.
		"missing intent":          `{"url":"` + fakePageURL + `"}`,
		"missing url":             `{"intent":"x"}`,
		"non-http url":            `{"intent":"x","url":"ftp://example.com/"}`,
		"userinfo url":            `{"intent":"x","url":"http://u:p@example.com/"}`,
		"bad mode":                `{"intent":"x","url":"http://example.com/","mode":"video"}`,
		"small viewport":          `{"intent":"x","url":"http://example.com/","viewport":{"width":100}}`,
		"too many selectors":      `{"intent":"x","url":"http://example.com/","selectors":` + longSelectors + `}`,
		"unknown action":          `{"intent":"x","url":"http://example.com/","actions":[{"type":"eval"}]}`,
		"screenshot-only field":   `{"intent":"x","url":"http://example.com/","mode":"screenshot","selectors":["a"]}`,
		"snapshot with full_page": `{"intent":"x","url":"http://example.com/","full_page":true}`,
		"navigate with selector":  `{"intent":"x","url":"http://example.com/","actions":[{"type":"navigate","url":"http://example.com/","selector":"a"}]}`,
		"scroll with both":        `{"intent":"x","url":"http://example.com/","actions":[{"type":"scroll","selector":"a","dy":10}]}`,
		"unknown member":          `{"intent":"x","url":"http://example.com/","script":"alert(1)"}`,
		"click with text":         `{"intent":"x","url":"http://example.com/","actions":[{"type":"click","selector":"a","text":"x"}]}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			result := callTool(t, tool, raw)
			if result.Code != tools.CodeInvalidArgs {
				t.Fatalf("code = %s, want invalid_args (%s)", result.Code, result.Error)
			}
		})
	}
	if got := len(f.recorded()); got != 0 {
		t.Errorf("commands = %d, want 0", got)
	}
}

func TestNavigateFirstActionNeedsNoURL(t *testing.T) {
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = "about:blank"
		s.measure = measurement(t)
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{"intent":"x","actions":[{"type":"navigate","url":"`+fakePageURL+`"}]}`)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	if !strings.Contains(result.Output, "url: "+fakePageURL) {
		t.Errorf("navigate action did not load the page:\n%s", result.Output)
	}
}

func TestWaitForSelector(t *testing.T) {
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.wait = true
		s.measure = measurement(t)
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{"intent":"x","url":"`+fakePageURL+`","wait_for":"#ready"}`)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	commands := f.recorded()
	waitIndex, measureIndex := -1, -1
	for index, command := range commands {
		if command.Method != "Runtime.evaluate" {
			continue
		}
		switch {
		case bytes.Contains(command.Params, []byte("web_render:wait")) && waitIndex < 0:
			waitIndex = index
		case bytes.Contains(command.Params, []byte("web_render:measure")) && measureIndex < 0:
			measureIndex = index
		}
	}
	if waitIndex < 0 {
		t.Fatalf("wait_for did not evaluate the selector: %v", commands)
	}
	if measureIndex < 0 || waitIndex > measureIndex {
		t.Errorf("wait index %d must precede measure index %d", waitIndex, measureIndex)
	}
}

func TestWaitForSelectorTimesOut(t *testing.T) {
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.wait = false
	})
	tool := newToolFor(t, f, 100*time.Millisecond)
	result := callTool(t, tool, `{"intent":"x","url":"`+fakePageURL+`","wait_for":"#never"}`)
	if result.Code != tools.CodeTimeout || !result.TimedOut {
		t.Fatalf("result = %+v, want timeout", result)
	}
}

func TestNavigationTimesOutWithoutLoad(t *testing.T) {
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.silentNavigation = true
	})
	tool := newToolFor(t, f, 100*time.Millisecond)
	result := callTool(t, tool, `{"intent":"x","url":"`+fakePageURL+`"}`)
	if result.Code != tools.CodeTimeout || !result.TimedOut {
		t.Fatalf("result = %+v, want timeout", result)
	}
}

func TestScreenshotReturnsANormalizedImage(t *testing.T) {
	var shot bytes.Buffer
	if err := png.Encode(&shot, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.screenshot = shot.Bytes()
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{"intent":"x","url":"`+fakePageURL+`","mode":"screenshot","clip":"#card"}`)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	if len(result.Images) != 1 || result.Images[0].Width != 3 || result.Images[0].Height != 2 {
		t.Fatalf("images = %+v", result.Images)
	}
	if !strings.Contains(result.Output, "image: 3x2 image/png") || !strings.Contains(result.Output, `mode: screenshot (clip "#card")`) {
		t.Errorf("caption = %q", result.Output)
	}
	foundClip := false
	for _, command := range f.recorded() {
		if command.Method == "Page.captureScreenshot" && bytes.Contains(command.Params, []byte(`"clip"`)) {
			foundClip = true
		}
	}
	if !foundClip {
		t.Errorf("clip was not sent to the engine")
	}
}

func TestScreenshotMapsImageErrors(t *testing.T) {
	var shot bytes.Buffer
	if err := png.Encode(&shot, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.screenshot = shot.Bytes()
	})
	tool := newToolFor(t, f, 5*time.Second)
	tool.SetImageNormalizer(func(string, []byte) (tools.Image, error) {
		return tools.Image{}, fmt.Errorf("%w: too big", tools.ErrTooLarge)
	})
	result := callTool(t, tool, `{"intent":"x","url":"`+fakePageURL+`","mode":"screenshot"}`)
	if result.Code != tools.CodeTooLarge {
		t.Fatalf("code = %s, want too_large (%s)", result.Code, result.Error)
	}
	tool.SetImageNormalizer(func(string, []byte) (tools.Image, error) {
		return tools.Image{}, nil
	})
	result = callTool(t, tool, `{"intent":"x","url":"`+fakePageURL+`","mode":"screenshot"}`)
	if !result.OK || len(result.Images) != 1 {
		t.Fatalf("empty image result = %+v", result)
	}
}

func TestFullPageCaptureUsesContentSize(t *testing.T) {
	var shot bytes.Buffer
	if err := png.Encode(&shot, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) {
		s.url = fakePageURL
		s.screenshot = shot.Bytes()
		s.contentWidth = 800
		s.contentHeight = 1500
	})
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{"intent":"x","url":"`+fakePageURL+`","mode":"screenshot","full_page":true}`)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	commands := f.recorded()
	found := false
	for _, command := range commands {
		if command.Method != "Page.captureScreenshot" {
			continue
		}
		found = true
		for _, want := range []string{`"width":800`, `"height":1500`} {
			if !bytes.Contains(command.Params, []byte(want)) {
				t.Errorf("capture params missing %s: %s", want, command.Params)
			}
		}
	}
	if !found {
		t.Fatal("no capture command")
	}
}

func TestCaptureAreaIsBoundedBeforeTheRequest(t *testing.T) {
	// A page controls the document size and a clip rect, so a request that asks
	// for a gigapixel surface is refused before the engine is asked to build it.
	var shot bytes.Buffer
	if err := png.Encode(&shot, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		args   string
		mutate func(*fakeState)
	}{
		"full page": {
			`{"intent":"x","url":"` + fakePageURL + `","mode":"screenshot","full_page":true}`,
			func(s *fakeState) { s.contentHeight = 1_000_000 },
		},
		"clip": {
			`{"intent":"x","url":"` + fakePageURL + `","mode":"screenshot","clip":"#huge"}`,
			func(s *fakeState) { s.clipRect = `{"x":0,"y":0,"width":20000,"height":10}` },
		},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeCDP(t)
			f.setState(func(s *fakeState) {
				s.url = fakePageURL
				s.screenshot = shot.Bytes()
				test.mutate(s)
			})
			tool := newToolFor(t, f, 5*time.Second)
			result := callTool(t, tool, test.args)
			if result.Code != tools.CodeTooLarge {
				t.Fatalf("code = %s, want too_large (%s)", result.Code, result.Error)
			}
			if got := f.count("Page.captureScreenshot"); got != 0 {
				t.Errorf("capture commands = %d, want 0 (the area is checked first)", got)
			}
		})
	}
}

func TestToolReusesOneConnection(t *testing.T) {
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) { s.url = fakePageURL; s.measure = measurement(t) })
	tool := newToolFor(t, f, 5*time.Second)
	for i := 0; i < 3; i++ {
		result := callTool(t, tool, `{"intent":"x","url":"`+fakePageURL+`"}`)
		if !result.OK {
			t.Fatalf("call %d: %+v", i, result)
		}
	}
	if got := f.count("Target.createTarget"); got != 1 {
		t.Errorf("createTarget calls = %d, want 1 (the connection is reused)", got)
	}
}

// closedTarget reports whether the tool asked the engine to close one target.
func closedTarget(f *fakeCDP, target string) bool {
	for _, command := range f.recorded() {
		if command.Method == "Target.closeTarget" && bytes.Contains(command.Params, []byte(`"`+target+`"`)) {
			return true
		}
	}
	return false
}

func TestDroppingTheConnectionClosesThePageTarget(t *testing.T) {
	// A target is browser-side state that outlives the socket, so dropping an
	// idle or failed connection closes the page instead of abandoning it.
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) { s.url = fakePageURL; s.measure = measurement(t) })
	tool := newToolFor(t, f, 5*time.Second)
	if result := callTool(t, tool, `{"intent":"x","url":"`+fakePageURL+`"}`); !result.OK {
		t.Fatalf("result = %+v", result)
	}
	tool.mu.Lock()
	tool.dropClientLocked()
	tool.mu.Unlock()
	if !closedTarget(f, "target-1") {
		t.Errorf("the page target was not closed: %+v", f.recorded())
	}
}

func TestAPageThatFailsToPrepareIsClosed(t *testing.T) {
	// The same is true of a page that never finished preparing; the next call
	// creates its own target, so the failed one must not be left behind.
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) { s.url = fakePageURL; s.failFrameTree = true })
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{"intent":"x","url":"`+fakePageURL+`"}`)
	if result.Code != tools.CodeFetchFailed {
		t.Fatalf("code = %s, want fetch_failed (%s)", result.Code, result.Error)
	}
	if got := f.count("Target.closeTarget"); got != 1 {
		t.Fatalf("closeTarget calls = %d, want the failed page only", got)
	}
	if !closedTarget(f, "target-1") {
		t.Errorf("the failed target was not the one closed: %+v", f.recorded())
	}
}

func TestAPageThatFailsToAttachIsClosed(t *testing.T) {
	// The target exists as soon as createTarget answers, so an attach that fails
	// must close it even though the client never bound a session.
	f := newFakeCDP(t)
	f.setState(func(s *fakeState) { s.url = fakePageURL; s.failAttach = true })
	tool := newToolFor(t, f, 5*time.Second)
	result := callTool(t, tool, `{"intent":"x","url":"`+fakePageURL+`"}`)
	if result.Code != tools.CodeFetchFailed {
		t.Fatalf("code = %s, want fetch_failed (%s)", result.Code, result.Error)
	}
	if !closedTarget(f, "target-1") {
		t.Errorf("the created target was not closed: %+v", f.recorded())
	}
}

func TestCheckRequest(t *testing.T) {
	cfg := Config{URL: "http://127.0.0.1:9222", AllowedOrigins: []string{"http://127.0.0.1:8080"}}
	for name, test := range map[string]struct {
		raw  string
		want error
	}{
		"allowed":             {`{"url":"http://127.0.0.1:8080/x"}`, nil},
		"denied":              {`{"url":"http://127.0.0.1:9999/"}`, &originDeniedError{}},
		"navigate denied":     {`{"actions":[{"type":"navigate","url":"http://127.0.0.1:9999/"}]}`, &originDeniedError{}},
		"malformed leaves it": {`{`, nil},
		"no target":           {`{"intent":"x"}`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			err := cfg.CheckRequest(jsontext.Value(test.raw))
			if test.want == nil {
				if err != nil {
					t.Fatalf("err = %v", err)
				}
				return
			}
			var denied *originDeniedError
			if !errors.As(err, &denied) {
				t.Fatalf("err = %v, want origin denied", err)
			}
		})
	}
	unconfigured := Config{AllowedOrigins: []string{}}
	if err := unconfigured.CheckRequest(jsontext.Value(`{"url":"http://127.0.0.1:9999/"}`)); err != nil {
		t.Errorf("unconfigured policy denied: %v", err)
	}
}
