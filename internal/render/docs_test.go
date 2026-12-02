package render

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// documentedNumber binds one numeric row in docs/limits.md to the constants
// that define it. want is built from those constants and must appear in the
// row's value cell; a deleted row fails too, so a cap cannot leave the
// reference unnoticed.
type documentedNumber struct {
	row    string
	want   []string
	source string
}

func TestDocumentedRenderNumbers(t *testing.T) {
	t.Parallel()
	doc := readDocsFile(t, "../../docs/limits.md")
	for _, tc := range documentedRenderNumbers() {
		value, ok := tableValue(doc, tc.row)
		if !ok {
			t.Errorf("docs/limits.md: no table row %q", tc.row)
			continue
		}
		for _, want := range tc.want {
			if !containsNumber(value, want) {
				t.Errorf("docs/limits.md row %q: value %q does not contain %q (from %s)", tc.row, value, want, tc.source)
			}
		}
		if extra := extraNumbers(value, tc.want); len(extra) > 0 {
			t.Errorf("docs/limits.md row %q: value %q states %s, which no bound constant defines", tc.row, value, strings.Join(extra, ", "))
		}
	}
}

// TestDocumentedRenderCoverage requires every row of the §1.1 cap table to
// have a number check, so a new cap cannot land without one. The one exception
// restates SDK image caps, which this repository does not define.
func TestDocumentedRenderCoverage(t *testing.T) {
	t.Parallel()
	doc := readDocsFile(t, "../../docs/limits.md")
	checked := make(map[string]bool)
	for _, tc := range documentedRenderNumbers() {
		checked[tc.row] = true
	}
	sdkOwned := map[string]bool{"Delivered screenshot": true}
	rows := sectionRows(doc, "### 1.1 ")
	if len(rows) == 0 {
		t.Fatal("docs/limits.md: no §1.1 table rows found")
	}
	for _, row := range rows {
		if !checked[row] && !sdkOwned[row] {
			t.Errorf("docs/limits.md §1.1 row %q has no number check; add it to documentedRenderNumbers or name it as SDK-owned", row)
		}
	}
}

func documentedRenderNumbers() []documentedNumber {
	return []documentedNumber{
		{
			row:    "Web render endpoint",
			want:   []string{sizeLabel(maxURLBytes)},
			source: "maxURLBytes",
		},
		{
			row:    "Web render key",
			want:   []string{sizeLabel(maxKeyBytes)},
			source: "maxKeyBytes",
		},
		{
			row: "Web render timeout",
			want: []string{
				secondsLabel(DefaultTimeout),
				fmt.Sprintf("max %d", int(MaxTimeout/time.Second)),
			},
			source: "DefaultTimeout, MaxTimeout",
		},
		{
			row:    "Viewport per axis",
			want:   []string{fmt.Sprintf("%d–%d CSS pixels", minViewportEdge, maxViewportEdge)},
			source: "minViewportEdge, maxViewportEdge",
		},
		{
			row:    "Selectors / styles / actions",
			want:   []string{fmt.Sprintf("%d / %d / %d", maxSelectors, maxStyles, maxActions)},
			source: "maxSelectors, maxStyles, maxActions",
		},
		{
			row:    "Selector length / action text",
			want:   []string{sizeLabel(maxSelectorLen) + " / " + sizeLabel(maxTextBytes)},
			source: "maxSelectorLen, maxTextBytes",
		},
		{
			row:    "Style name / intent",
			want:   []string{sizeLabel(maxStyleNameLen) + " / " + strconv.Itoa(maxIntentChars) + " characters"},
			source: "maxStyleNameLen, maxIntentChars",
		},
		{
			row:    "Final and popup URL",
			want:   []string{sizeLabel(maxURLBytes)},
			source: "maxURLBytes",
		},
		{
			row:    "Document ready state",
			want:   []string{sizeLabel(maxReadyBytes)},
			source: "maxReadyBytes",
		},
		{
			row:    "Scroll offset",
			want:   []string{"±" + countLabel(maxActionOffset)},
			source: "maxActionOffset",
		},
		{
			row:    "Snapshot output",
			want:   []string{sizeLabel(MaxSnapshotBytes)},
			source: "MaxSnapshotBytes",
		},
		{
			row: "Selector matches",
			want: []string{
				strconv.Itoa(maxMatchesPerSelector) + " per selector",
				strconv.Itoa(maxMatchesTotal) + " per call",
			},
			source: "maxMatchesPerSelector, maxMatchesTotal",
		},
		{
			row: "Accessibility nodes",
			want: []string{
				strconv.Itoa(maxAXNodes) + " named",
				countLabel(maxAXVisited) + " visited",
				strconv.Itoa(maxAXDepth) + " levels",
			},
			source: "maxAXNodes, maxAXVisited, maxAXDepth",
		},
		{
			row:    "Element label / text, style value, AX name / property",
			want:   []string{fmt.Sprintf("%d / %d / %d / %d / %d bytes", maxLabelBytes, maxElementTextBytes, maxStyleValueBytes, maxAXNameBytes, maxAXPropertyBytes)},
			source: "maxLabelBytes, maxElementTextBytes, maxStyleValueBytes, maxAXNameBytes, maxAXPropertyBytes",
		},
		{
			row:    "Tool error message",
			want:   []string{sizeLabel(maxErrorBytes)},
			source: "maxErrorBytes",
		},
		{
			row: "Screenshot request area",
			want: []string{
				countLabel(maxCaptureEdge) + " CSS pixels",
				strconv.Itoa(maxCapturePixels/1_000_000) + " megapixels",
			},
			source: "maxCaptureEdge, maxCapturePixels",
		},
		{
			row:    "Screenshot base64 before decode",
			want:   []string{sizeLabel(maxCaptureBase64)},
			source: "maxCaptureBase64",
		},
		{
			row:    "Assembled / written CDP message",
			want:   []string{sizeLabel(maxWebSocketMessage) + " / " + sizeLabel(maxWebSocketWrite)},
			source: "maxWebSocketMessage, maxWebSocketWrite",
		},
		{
			row:    "CDP discovery response (`/json/version`)",
			want:   []string{sizeLabel(maxDiscoveryBytes)},
			source: "maxDiscoveryBytes",
		},
		{
			row: "Idle connection",
			want: []string{
				secondsLabel(defaultIdleTimeout),
				strconv.Itoa(int(pageCloseTimeout/time.Second)) + "-second",
			},
			source: "defaultIdleTimeout, pageCloseTimeout",
		},
	}
}

// TestDocumentedDeclarationSize pins the size in web-render.md to the schema
// it describes. The reference counts parameters, description, and name, not
// the JSON framing the SDK puts around them.
func TestDocumentedDeclarationSize(t *testing.T) {
	t.Parallel()
	doc := readDocsFile(t, "../../docs/web-render.md")
	schema := Schema()
	size := len(schema.Name) + len(schema.Description) + len(schema.Parameters)
	item, ok := listItemContaining(doc, "**Declared unconditionally.**")
	if !ok {
		t.Fatal("docs/web-render.md: no item that declares the tool unconditionally")
	}
	wants := []string{countLabel(size) + " bytes", fmt.Sprintf("%.1f KiB", float64(size)/1024)}
	for _, want := range wants {
		if !containsNumber(item, want) {
			t.Errorf("docs/web-render.md: declaration item does not contain %q; the schema is %d bytes", want, size)
		}
	}
	if extra := extraNumbers(item, wants); len(extra) > 0 {
		t.Errorf("docs/web-render.md: declaration item states %s, which the schema does not define", strings.Join(extra, ", "))
	}
}

// TestDocumentedNumberBoundary pins the rule that a documented number must
// stand alone: "115 minutes" does not contain the 15 minutes the tree defines.
func TestDocumentedNumberBoundary(t *testing.T) {
	t.Parallel()
	cases := []struct {
		value string
		want  string
		ok    bool
	}{
		{value: "15 minutes", want: "15 minutes", ok: true},
		{value: "115 minutes", want: "15 minutes", ok: false},
		{value: "115 minutes and 15 minutes", want: "15 minutes", ok: true},
		{value: "(15 minutes)", want: "15 minutes", ok: true},
		{value: "max 120", want: "max 120", ok: true},
		{value: "max 1200", want: "max 120", ok: false},
		{value: "4 KiB, after sanitization", want: "4 KiB", ok: true},
		{value: "14 KiB", want: "4 KiB", ok: false},
	}
	for _, tc := range cases {
		if got := containsNumber(tc.value, tc.want); got != tc.ok {
			t.Errorf("containsNumber(%q, %q) = %v, want %v", tc.value, tc.want, got, tc.ok)
		}
	}
}

// readDocsFile reads a reference page from a package test.
func readDocsFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// tableValue returns the value cell of the first table row whose first cell is
// label. Cells in limits.md never contain a literal pipe.
func tableValue(doc, label string) (string, bool) {
	for line := range strings.Lines(doc) {
		cells := strings.Split(line, "|")
		if len(cells) < 4 || strings.TrimSpace(cells[1]) != label {
			continue
		}
		return strings.TrimSpace(cells[2]), true
	}
	return "", false
}

// sectionRows returns the first cell of every table row under heading, up to
// the next heading.
func sectionRows(doc, heading string) []string {
	var rows []string
	in := false
	for line := range strings.Lines(doc) {
		switch {
		case strings.HasPrefix(line, "### "):
			in = strings.HasPrefix(line, heading)
			continue
		case strings.HasPrefix(line, "## "):
			in = false
			continue
		case !in || !strings.HasPrefix(line, "|"):
			continue
		}
		cells := strings.Split(line, "|")
		if len(cells) < 3 {
			continue
		}
		label := strings.TrimSpace(cells[1])
		if label == "" || label == "Cap" || strings.HasPrefix(label, "---") {
			continue
		}
		rows = append(rows, label)
	}
	return rows
}

// containsNumber reports whether value contains want as a complete numeric
// phrase. A digit directly before or after the match means the page states a
// different number that happens to contain this one, such as "115 minutes"
// for "15 minutes".
func containsNumber(value, want string) bool {
	for offset := 0; offset+len(want) <= len(value); {
		i := strings.Index(value[offset:], want)
		if i < 0 {
			return false
		}
		start := offset + i
		end := start + len(want)
		if (start == 0 || !isDigit(value[start-1])) && (end == len(value) || !isDigit(value[end])) {
			return true
		}
		offset = start + 1
	}
	return false
}

func isDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

// extraNumbers returns the numbers in text that no want names, so a cell
// cannot state the bound value and a contradicted one beside it.
func extraNumbers(text string, wants []string) []string {
	allowed := make(map[string]bool)
	for _, want := range wants {
		for _, n := range numberTokens(want) {
			allowed[n] = true
		}
	}
	var extra []string
	for _, n := range numberTokens(text) {
		if !allowed[n] {
			extra = append(extra, n)
		}
	}
	return extra
}

// numberTokens returns the digit runs in s, keeping thousands separators and
// decimal points. A trailing separator is punctuation, not part of the value.
func numberTokens(s string) []string {
	var tokens []string
	for i := 0; i < len(s); {
		if !isDigit(s[i]) {
			i++
			continue
		}
		start := i
		for i < len(s) && (isDigit(s[i]) || s[i] == ',' || s[i] == '.') {
			i++
		}
		tokens = append(tokens, strings.TrimRight(s[start:i], ".,"))
	}
	return tokens
}

// TestDocumentedNumberExtras pins that a bound cell cannot also state a
// number that no constant defines, such as "4 KiB (was 8 KiB)".
func TestDocumentedNumberExtras(t *testing.T) {
	t.Parallel()
	cases := []struct {
		text  string
		wants []string
		extra string
	}{
		{text: "4 KiB", wants: []string{"4 KiB"}, extra: ""},
		{text: "4 KiB (was 8 KiB)", wants: []string{"4 KiB"}, extra: "8"},
		{text: "±100,000 pixels", wants: []string{"±100,000"}, extra: ""},
		{text: "3.6 KiB (3,674 bytes)", wants: []string{"3.6 KiB", "3,674 bytes"}, extra: ""},
	}
	for _, tc := range cases {
		if got := strings.Join(extraNumbers(tc.text, tc.wants), ", "); got != tc.extra {
			t.Errorf("extraNumbers(%q) = %q, want %q", tc.text, got, tc.extra)
		}
	}
}

// listItemContaining returns the first Markdown list item that contains marker.
func listItemContaining(doc, marker string) (string, bool) {
	lines := strings.Split(doc, "\n")
	for i, line := range lines {
		if !strings.HasPrefix(line, "- ") || !strings.Contains(line, marker) {
			continue
		}
		end := i + 1
		for end < len(lines) && !strings.HasPrefix(lines[end], "- ") && strings.TrimSpace(lines[end]) != "" {
			end++
		}
		return strings.Join(lines[i:end], "\n"), true
	}
	return "", false
}

// sizeLabel formats a byte count the way limits.md writes it: whole MiB, whole
// KiB, or bytes.
func sizeLabel(bytes int) string {
	switch {
	case bytes == 0:
		return "0 bytes"
	case bytes%(1<<20) == 0:
		return strconv.Itoa(bytes>>20) + " MiB"
	case bytes%(1<<10) == 0:
		return strconv.Itoa(bytes>>10) + " KiB"
	default:
		return strconv.Itoa(bytes) + " bytes"
	}
}

// countLabel formats a count with thousands separators.
func countLabel(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// secondsLabel formats a duration in whole seconds.
func secondsLabel(d time.Duration) string {
	return strconv.Itoa(int(d/time.Second)) + " seconds"
}
