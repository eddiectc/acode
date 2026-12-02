package render

import (
	"context"
	"encoding/json/jsontext"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Calibration compares two CDP engines on one fixture page. It is the gate that
// decides whether an engine other than the reference can be trusted for
// measurement, and it is skipped unless both endpoints are named: CI carries no
// browser, and the fake-CDP tests are the ones that must always run.
const (
	calibrationEnvA = "ACODE_RENDER_CALIBRATION_A"
	calibrationEnvB = "ACODE_RENDER_CALIBRATION_B"
)

// Tolerances. A sub-pixel difference is rounding; anything larger is a
// measurement the agent would act on differently.
const (
	calibrationRectTolerance   = 1.0
	calibrationLengthTolerance = 1.0
	calibrationColorTolerance  = 4
)

// calibrationPage exercises the layout facts an audit depends on: padding and
// borders on a fixed box, a flex row, nested text with a font-size, a control
// with a UA-default box, and a below-fold element.
const calibrationPage = `<!doctype html><html><head><title>Calibration</title><style>
html,body{margin:0;padding:0}
#box{box-sizing:content-box;width:300px;padding:12px;margin:10px;border:2px solid rgb(51,51,51);background:rgb(238,238,238)}
#row{display:flex;gap:8px;padding:6px}
#row > div{width:40px;height:20px;background:rgb(200,200,200)}
#text{font-size:13px;line-height:1.5}
#below{margin-top:1400px;height:40px;width:120px;background:rgb(0,0,0)}
</style></head><body>
<div id="box"><h1 id="title">Calibration</h1><p id="text">A line of text that wraps inside the box.</p></div>
<div id="row"><div id="cell-a"></div><div id="cell-b"></div></div>
<button id="save">Save</button><input id="q" type="text">
<div id="below"></div>
</body></html>`

// calibrationArgs is the one call both engines receive.
const calibrationArgs = `{
	"intent":"calibrate the measurement path",
	"url":%q,
	"viewport":{"width":800,"height":600},
	"selectors":["#box","#title","#text","#row","#cell-a","#save","#q","#below"],
	"styles":["display","position","font-size","font-weight","line-height","text-align","overflow-x","overflow-y","color","background-color","padding-top","padding-left","border-top-width","border-left-width","margin-top"],
	"ax":true
}`

// calibrationResult is what one engine reported.
type calibrationResult struct {
	document  measuredDocument
	finalURL  string
	axLines   []string
	snapshot  string
	viewportW int
}

// calibrationRun measures the fixture through one endpoint.
func calibrationRun(t *testing.T, endpoint, pageURL string) calibrationResult {
	t.Helper()
	tool, err := New(Config{
		URL:            endpoint,
		Timeout:        60 * time.Second,
		AllowedOrigins: []string{originOf(t, pageURL)},
	})
	if err != nil {
		t.Fatalf("%s: New: %v", endpoint, err)
	}
	tool.idle = 0
	tool.SetImageNormalizer(fakeNormalizer)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	prepared, err := parseArgs(jsontext.Value(fmt.Sprintf(calibrationArgs, pageURL)))
	if err != nil {
		t.Fatalf("parseArgs: %v", err)
	}
	client, err := tool.ensureClient(ctx)
	if err != nil {
		t.Fatalf("%s: connect: %v", endpoint, err)
	}
	defer tool.dropClientLocked()
	result, err := tool.execute(ctx, client, prepared)
	if err != nil {
		t.Fatalf("%s: execute: %v", endpoint, err)
	}
	if !result.OK {
		t.Fatalf("%s: %s: %s", endpoint, result.Code, result.Error)
	}
	measured, err := measure(ctx, client, prepared)
	if err != nil {
		t.Fatalf("%s: measure: %v", endpoint, err)
	}
	nodes, err := client.accessibilityTree(ctx)
	if err != nil {
		t.Fatalf("%s: accessibility: %v", endpoint, err)
	}
	// The location is read the way the tool reads it: the measurement does not
	// carry a URL, because the value the tool reports and checks is the one it
	// read, not a second copy the page controls.
	location, err := client.evalString(ctx, "location.href")
	if err != nil {
		t.Fatalf("%s: read location: %v", endpoint, err)
	}
	return calibrationResult{
		document:  measured,
		finalURL:  location,
		axLines:   calibrationAXLines(nodes),
		snapshot:  result.Output,
		viewportW: round(measured.Viewport.Width),
	}
}

// originOf returns the normalized origin of one URL.
func originOf(t *testing.T, rawURL string) string {
	t.Helper()
	origin, err := normalizedOrigin(rawURL)
	if err != nil {
		t.Fatalf("origin of %q: %v", rawURL, err)
	}
	return origin
}

// calibrationAXLines renders the reported tree as comparable lines.
func calibrationAXLines(nodes []axNode) []string {
	byID := make(map[string]*axNode, len(nodes))
	child := make(map[string]bool, len(nodes))
	for index := range nodes {
		node := &nodes[index]
		byID[node.NodeID] = node
		for _, id := range node.ChildIDs {
			child[id] = true
		}
	}
	var lines []string
	visited := make(map[string]bool, len(nodes))
	var walk func(id string)
	walk = func(id string) {
		node := byID[id]
		if node == nil || visited[id] {
			return
		}
		visited[id] = true
		if !axSkipped(node) {
			lines = append(lines, formatAXNode(node, 0))
		}
		for _, next := range node.ChildIDs {
			walk(next)
		}
	}
	for index := range nodes {
		if !child[nodes[index].NodeID] {
			walk(nodes[index].NodeID)
		}
	}
	return lines
}

// TestCalibration compares two engines on the fixture page. Both endpoints must
// be named; with only one, the test skips rather than compares an engine with
// itself.
func TestCalibration(t *testing.T) {
	endpointA := os.Getenv(calibrationEnvA)
	endpointB := os.Getenv(calibrationEnvB)
	if endpointA == "" || endpointB == "" {
		t.Skipf("%s and %s must name two CDP endpoints", calibrationEnvA, calibrationEnvB)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, calibrationPage)
	}))
	t.Cleanup(server.Close)
	pageURL := server.URL + "/"

	a := calibrationRun(t, endpointA, pageURL)
	b := calibrationRun(t, endpointB, pageURL)
	if a.finalURL != pageURL || b.finalURL != pageURL {
		t.Fatalf("final URLs = %q / %q, want %q", a.finalURL, b.finalURL, pageURL)
	}
	if a.viewportW != 800 || b.viewportW != 800 {
		t.Fatalf("viewport widths = %d / %d, want 800", a.viewportW, b.viewportW)
	}

	problems := compareDocuments(a.document, b.document)
	problems = append(problems, compareAX(a.axLines, b.axLines)...)
	for _, problem := range problems {
		t.Errorf("%s", problem)
	}
	if len(problems) > 0 {
		t.Logf("A snapshot:\n%s", a.snapshot)
		t.Logf("B snapshot:\n%s", b.snapshot)
	}
}

// compareDocuments reports every measured difference beyond tolerance. The
// comparison is length-aware on every axis: a group, an item, or a rejected
// selector that only one engine reported is a difference, not a prefix to skip,
// because the shorter result would otherwise compare as agreeing.
func compareDocuments(a, b measuredDocument) []string {
	var problems []string
	for _, axis := range []struct {
		name string
		a, b float64
	}{
		{"document width", a.Document.Width, b.Document.Width},
		{"document height", a.Document.Height, b.Document.Height},
		{"viewport width", a.Viewport.Width, b.Viewport.Width},
		{"viewport height", a.Viewport.Height, b.Viewport.Height},
	} {
		if diff := math.Abs(axis.a - axis.b); diff > calibrationRectTolerance {
			problems = append(problems, fmt.Sprintf("%s: A=%.1f B=%.1f", axis.name, axis.a, axis.b))
		}
	}
	problems = append(problems, compareMeasurementErrors(a, b)...)
	if len(a.Groups) != len(b.Groups) {
		problems = append(problems, fmt.Sprintf("selector groups: A=%d B=%d", len(a.Groups), len(b.Groups)))
	}
	for index, groupA := range a.Groups {
		if index >= len(b.Groups) {
			break
		}
		groupB := b.Groups[index]
		if groupA.Selector != groupB.Selector {
			problems = append(problems, fmt.Sprintf("selector %d: A=%q B=%q", index, groupA.Selector, groupB.Selector))
			continue
		}
		if groupA.Count != groupB.Count {
			problems = append(problems, fmt.Sprintf("%s: matches A=%d B=%d", groupA.Selector, groupA.Count, groupB.Count))
			continue
		}
		if len(groupA.Items) != len(groupB.Items) {
			problems = append(problems, fmt.Sprintf("%s: shown items A=%d B=%d",
				groupA.Selector, len(groupA.Items), len(groupB.Items)))
		}
		for item := 0; item < len(groupA.Items) && item < len(groupB.Items); item++ {
			itemA, itemB := groupA.Items[item], groupB.Items[item]
			label := fmt.Sprintf("%s[%d]", groupA.Selector, item)
			for _, rect := range []struct {
				name string
				a, b float64
			}{
				{"x", itemA.Rect.X, itemB.Rect.X},
				{"y", itemA.Rect.Y, itemB.Rect.Y},
				{"width", itemA.Rect.Width, itemB.Rect.Width},
				{"height", itemA.Rect.Height, itemB.Rect.Height},
			} {
				if diff := math.Abs(rect.a - rect.b); diff > calibrationRectTolerance {
					problems = append(problems, fmt.Sprintf("%s rect %s: A=%.1f B=%.1f", label, rect.name, rect.a, rect.b))
				}
			}
			if itemA.Visible != itemB.Visible {
				problems = append(problems, fmt.Sprintf("%s visible: A=%v B=%v", label, itemA.Visible, itemB.Visible))
			}
			for _, name := range sortedKeys(itemA.Styles, itemB.Styles) {
				valueA, valueB := itemA.Styles[name], itemB.Styles[name]
				if ok, detail := stylesAgree(valueA, valueB); !ok {
					problems = append(problems, fmt.Sprintf("%s %s: A=%q B=%q (%s)", label, name, valueA, valueB, detail))
				}
			}
		}
	}
	return problems
}

// compareMeasurementErrors reports which selectors each engine rejected. The
// message text is engine-specific and is not compared: which selectors failed
// is what decides whether the call answers invalid_args, so a difference there
// is a fidelity defect.
func compareMeasurementErrors(a, b measuredDocument) []string {
	var problems []string
	if len(a.Errors) != len(b.Errors) {
		problems = append(problems, fmt.Sprintf("measurement errors: A=%d B=%d", len(a.Errors), len(b.Errors)))
	}
	for index, errA := range a.Errors {
		if index >= len(b.Errors) {
			break
		}
		errB := b.Errors[index]
		if errA.Index != errB.Index || errA.Selector != errB.Selector {
			problems = append(problems, fmt.Sprintf("measurement error %d: A=%d %q B=%d %q",
				index, errA.Index, errA.Selector, errB.Index, errB.Selector))
		}
	}
	return problems
}

// sortedKeys returns the union of two style maps in a stable order.
func sortedKeys(one, two map[string]string) []string {
	seen := make(map[string]bool, len(one)+len(two))
	keys := make([]string, 0, len(one)+len(two))
	for _, m := range []map[string]string{one, two} {
		for key := range m {
			if !seen[key] {
				seen[key] = true
				keys = append(keys, key)
			}
		}
	}
	sortStrings(keys)
	return keys
}

// sortStrings is a small insertion sort so the test needs no import for one
// call.
func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

// stylesAgree compares one computed value. Colors and lengths are compared
// numerically; everything else must match exactly.
func stylesAgree(a, b string) (bool, string) {
	if a == b {
		return true, ""
	}
	if colorA, okA := parseColor(a); okA {
		if colorB, okB := parseColor(b); okB {
			for channel := range colorA {
				if diff := colorA[channel] - colorB[channel]; diff > calibrationColorTolerance || diff < -calibrationColorTolerance {
					return false, "color channel differs"
				}
			}
			return true, ""
		}
	}
	if lengthA, okA := parseLength(a); okA {
		if lengthB, okB := parseLength(b); okB {
			if diff := math.Abs(lengthA - lengthB); diff > calibrationLengthTolerance {
				return false, "length differs"
			}
			return true, ""
		}
	}
	return false, "not comparable"
}

// parseColor reads an rgb() or rgba() value into channels.
func parseColor(value string) ([3]int, bool) {
	var channels [3]int
	open := strings.IndexByte(value, '(')
	if open < 0 || !strings.HasPrefix(value, "rgb") {
		return channels, false
	}
	body := strings.TrimSuffix(value[open+1:], ")")
	parts := strings.Split(body, ",")
	if len(parts) < 3 {
		return channels, false
	}
	for index := 0; index < 3; index++ {
		channel, err := strconv.ParseFloat(strings.TrimSpace(parts[index]), 64)
		if err != nil {
			return channels, false
		}
		channels[index] = int(math.Round(channel))
	}
	return channels, true
}

// parseLength reads a px length.
func parseLength(value string) (float64, bool) {
	if !strings.HasSuffix(value, "px") {
		return 0, false
	}
	number, err := strconv.ParseFloat(strings.TrimSuffix(value, "px"), 64)
	if err != nil {
		return 0, false
	}
	return number, true
}

// compareAX reports accessibility differences. Role, name, and state are what a
// contrast or touch-target audit reads, so a mismatch is a fidelity defect.
func compareAX(a, b []string) []string {
	var problems []string
	limit := len(a)
	if len(b) < limit {
		limit = len(b)
	}
	for index := 0; index < limit; index++ {
		if a[index] != b[index] {
			problems = append(problems, fmt.Sprintf("ax[%d]: A=%q B=%q", index, a[index], b[index]))
		}
	}
	if len(a) != len(b) {
		problems = append(problems, fmt.Sprintf("ax node count: A=%d B=%d", len(a), len(b)))
	}
	return problems
}

// TestCalibrationComparisonIsNotVacuous pins the comparison itself: identical
// input must agree, and a one-pixel move must not.
func TestCalibrationComparisonIsNotVacuous(t *testing.T) {
	t.Parallel()
	item := func(x float64) measuredItem {
		return measuredItem{
			Label:  "div#box",
			Rect:   measuredRect{X: x, Y: 10, Width: 300, Height: 40},
			Styles: map[string]string{"color": "rgb(51, 51, 51)", "padding-top": "12px", "display": "block"},
		}
	}
	group := func(x float64) []measuredGroup {
		return []measuredGroup{{Selector: "#box", Count: 1, Items: []measuredItem{item(x)}}}
	}
	document := func(x float64) measuredDocument {
		return measuredDocument{
			Document: measuredSize{Width: 800, Height: 2000},
			Viewport: measuredSize{Width: 800, Height: 600},
			Groups:   group(x),
		}
	}
	if problems := compareDocuments(document(10), document(10)); len(problems) != 0 {
		t.Fatalf("identical measurements disagreed: %v", problems)
	}
	if problems := compareDocuments(document(10), document(12)); len(problems) == 0 {
		t.Fatal("a two-pixel move went unreported")
	}
	if problems := compareDocuments(document(10), document(10.5)); len(problems) != 0 {
		t.Fatalf("sub-pixel rounding was reported: %v", problems)
	}
	// The viewport is a measurement too: a clamped height moves the layout and
	// the caption without moving the document rects.
	clamped := document(10)
	clamped.Viewport.Height = 900
	if problems := compareDocuments(document(10), clamped); len(problems) == 0 {
		t.Fatal("a clamped viewport was accepted")
	}
	// Length is an axis too: an engine that reports no group, one match fewer,
	// or a rejected selector must not compare as agreeing with the fuller
	// result just because the loop runs out.
	empty := document(10)
	empty.Groups = nil
	if problems := compareDocuments(document(10), empty); len(problems) == 0 {
		t.Fatal("an engine that reported no selector group was accepted")
	}
	shorter := document(10)
	shorter.Groups[0].Count = 2
	longer := document(10)
	longer.Groups[0].Count = 2
	longer.Groups[0].Items = append(longer.Groups[0].Items, item(10))
	if problems := compareDocuments(shorter, longer); len(problems) == 0 {
		t.Fatal("a match one engine reported was accepted against the shorter result")
	}
	rejected := document(10)
	rejected.Errors = []measuredError{{Index: 0, Selector: "#box", Message: "is not a valid selector"}}
	if problems := compareDocuments(document(10), rejected); len(problems) == 0 {
		t.Fatal("a selector one engine rejected was accepted")
	}
	// The message text is engine-specific; only which selectors failed counts.
	wording := document(10)
	wording.Errors = []measuredError{{Index: 0, Selector: "#box", Message: "different wording"}}
	other := document(10)
	other.Errors = []measuredError{{Index: 0, Selector: "#box", Message: "is not a valid selector"}}
	if problems := compareDocuments(wording, other); len(problems) != 0 {
		t.Fatalf("engine-specific message wording was reported: %v", problems)
	}
	if problems := compareAX([]string{"heading name=\"T\" level=1"}, []string{"heading name=\"T\" level=1"}); len(problems) != 0 {
		t.Fatalf("identical trees disagreed: %v", problems)
	}
	if problems := compareAX([]string{"heading name=\"T\" level=1"}, []string{"heading name=\"T\" level=2"}); len(problems) == 0 {
		t.Fatal("a heading level change went unreported")
	}
	if ok, _ := stylesAgree("rgb(51, 51, 51)", "rgb(53, 51, 51)"); !ok {
		t.Error("a color inside tolerance was reported")
	}
	if ok, _ := stylesAgree("rgb(51, 51, 51)", "rgb(90, 51, 51)"); ok {
		t.Error("a color outside tolerance was accepted")
	}
	if ok, _ := stylesAgree("12px", "13.5px"); ok {
		t.Error("a length outside tolerance was accepted")
	}
	if ok, _ := stylesAgree("flex", "block"); ok {
		t.Error("a discrete value change was accepted")
	}
}

// TestCalibrationFixtureIsMeasurable proves the fixture itself renders the
// boxes the comparison reads, so a fixture typo cannot make calibration pass
// vacuously.
func TestCalibrationFixtureIsMeasurable(t *testing.T) {
	endpoint := os.Getenv(calibrationEnvA)
	if endpoint == "" {
		t.Skipf("%s is not set; a running CDP sidecar is required", calibrationEnvA)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, calibrationPage)
	}))
	t.Cleanup(server.Close)
	result := calibrationRun(t, endpoint, server.URL+"/")
	if len(result.axLines) == 0 {
		t.Fatal("the fixture produced no accessibility nodes")
	}
	for _, group := range result.document.Groups {
		if group.Count != 1 {
			t.Errorf("%s matched %d elements, want 1", group.Selector, group.Count)
		}
		if len(group.Items) == 1 && group.Items[0].Rect.Width <= 0 {
			t.Errorf("%s has no width", group.Selector)
		}
	}
}
