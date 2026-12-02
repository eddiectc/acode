package tui

import (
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

// TestDocumentedTUINumbers checks every limits.md §2 cap this package defines
// against the constant behind it. The §1 steering row is here as well: the
// composer cap is the same constant, and this package owns it.
func TestDocumentedTUINumbers(t *testing.T) {
	t.Parallel()
	doc := readDocsFile(t, "../../docs/limits.md")
	requireUniqueRows(t, doc)
	for _, tc := range documentedTUINumbers() {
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
			t.Errorf("docs/limits.md row %q: value %q states %s, which no constant defines", tc.row, value, strings.Join(extra, ", "))
		}
	}
}

// TestDocumentedTUICoverage requires every §2 row whose value cell states a
// number to be bound to a constant or named with the reason it cannot be, so a
// new cap cannot land with no check behind it.
func TestDocumentedTUICoverage(t *testing.T) {
	t.Parallel()
	doc := readDocsFile(t, "../../docs/limits.md")
	requireUniqueRows(t, doc)
	bound := make(map[string]bool)
	for _, tc := range documentedTUINumbers() {
		bound[tc.row] = true
	}
	unbound := tuiUnboundRows()
	rows := sectionTable(doc, "## 2. ")
	if len(rows) == 0 {
		t.Fatal("docs/limits.md: no §2 table rows found")
	}
	for _, row := range rows {
		if !hasDigit(row.value) || bound[row.label] {
			continue
		}
		if reason := unbound[row.label]; reason == "" {
			t.Errorf("docs/limits.md §2 row %q states a number and has no check; bind it in documentedTUINumbers or name the reason in tuiUnboundRows", row.label)
		}
	}
	for row, reason := range unbound {
		if reason == "" {
			t.Errorf("docs/limits.md §2 row %q is listed without a reason", row)
		}
		if bound[row] {
			t.Errorf("docs/limits.md §2 row %q is both bound and listed as unbound", row)
		}
		if !hasRow(rows, row) {
			t.Errorf("docs/limits.md §2 has no row %q; drop the unbound entry", row)
		}
	}
}

// tuiUnboundRows names the §2 rows whose number this package does not define,
// with the reason. A row leaves this map by being bound above.
func tuiUnboundRows() map[string]string {
	return map[string]string{
		"Resume picker sessions / head": "bound by TestDocumentedHostNumbers in cmd/acode against maxPreviousSessions and sessionHeadEvents",
		"Thinking effort picker":        "names a key binding and the model's advertised effort list; no app cap",
	}
}

func documentedTUINumbers() []documentedNumber {
	halfExchange := sizeLabel(exchangePayloadBytes / 2)
	return []documentedNumber{
		{
			row:    "Task/steering message",
			want:   []string{sizeLabel(maxSubmissionBytes)},
			source: "maxSubmissionBytes",
		},
		{
			row:    "Steering message",
			want:   []string{sizeLabel(maxSubmissionBytes)},
			source: "maxSubmissionBytes",
		},
		{
			row:    "External editor draft",
			want:   []string{sizeLabel(maxSubmissionBytes)},
			source: "maxSubmissionBytes",
		},
		{
			row:    "Transcript items",
			want:   []string{countLabel(maxTranscriptItems)},
			source: "maxTranscriptItems",
		},
		{
			row:    "Transcript text",
			want:   []string{sizeLabel(maxTranscriptText)},
			source: "maxTranscriptText",
		},
		{
			row:    "Assistant text per item",
			want:   []string{sizeLabel(maxTranscriptItemText) + " displayed"},
			source: "maxTranscriptItemText",
		},
		{
			row:    "Thinking text per item",
			want:   []string{sizeLabel(maxThinkingItemText) + " displayed"},
			source: "maxThinkingItemText",
		},
		{
			row:    "Markdown source per item",
			want:   []string{sizeLabel(maxMarkdownBytes)},
			source: "maxMarkdownBytes",
		},
		{
			row:    "Markdown blocks per item",
			want:   []string{countLabel(maxMarkdownBlocks)},
			source: "maxMarkdownBlocks",
		},
		{
			row:    "Markdown nesting",
			want:   []string{strconv.Itoa(maxMarkdownDepth) + " levels"},
			source: "maxMarkdownDepth",
		},
		{
			row:    "Table columns / rows",
			want:   []string{strconv.Itoa(maxTableColumns) + " / " + strconv.Itoa(maxTableRows) + " displayed"},
			source: "maxTableColumns, maxTableRows",
		},
		{
			row:    "File picker entries",
			want:   []string{countLabel(maxFilePickerEntries) + " per directory"},
			source: "maxFilePickerEntries",
		},
		{
			row:    "Overlay stack",
			want:   []string{strconv.Itoa(maxOverlayStack)},
			source: "maxOverlayStack",
		},
		{
			row:    "Agent roster",
			want:   []string{strconv.Itoa(hubVisibleRows) + " rows"},
			source: "hubVisibleRows",
		},
		{
			row:    "Agent settings editor",
			want:   []string{strconv.Itoa(maxAgentSettingInputBytes) + " bytes"},
			source: "maxAgentSettingInputBytes",
		},
		{
			row: "Model exchange view",
			want: []string{
				sizeLabel(exchangePayloadBytes) + " per payload",
				"(" + halfExchange + " head + " + halfExchange + " tail)",
			},
			source: "exchangePayloadBytes",
		},
		{
			row:    "Status-line error notice",
			want:   []string{strconv.Itoa(noticeBytes) + " bytes"},
			source: "noticeBytes",
		},
		{
			row:    "Config settings editor",
			want:   []string{strconv.Itoa(maxSettingInputBytes) + " bytes"},
			source: "maxSettingInputBytes",
		},
		{
			row: "Image file / dimensions",
			want: []string{
				sizeLabel(maxImageBytes) + " / " + strconv.Itoa(maxImageDimension) + "×" + strconv.Itoa(maxImageDimension),
			},
			source: "maxImageBytes, maxImageDimension",
		},
		{
			row: "Decoded image pixels",
			want: []string{
				strconv.Itoa(maxImagePixels>>20) + " Mi",
				"(" + strconv.Itoa(maxImageDimension) + "×" + strconv.Itoa(maxImageDimension) + " max)",
			},
			source: "maxImagePixels, maxImageDimension",
		},
		{
			row:    "Images per transcript",
			want:   []string{strconv.Itoa(maxImages)},
			source: "maxImages",
		},
		{
			row:    "Image thumbnail cache",
			want:   []string{strconv.Itoa(maxImageCache) + " entries"},
			source: "maxImageCache",
		},
		{
			row: "Image thumbnail",
			want: []string{
				strconv.Itoa(maxThumbCols) + "×" + strconv.Itoa(maxThumbRows) + " cells",
			},
			source: "maxThumbCols, maxThumbRows",
		},
		{
			row: "Tool output",
			want: []string{
				sizeLabel(toolBodyBytes) + " or",
				strconv.Itoa(toolBodyLines) + " lines expanded",
			},
			source: "toolBodyBytes, toolBodyLines",
		},
		{
			row:    "Transcript fold",
			want:   []string{strconv.Itoa(foldedTailRows) + " rendered rows"},
			source: "foldedTailRows",
		},
		{
			row:    "Todo widget",
			want:   []string{strconv.Itoa(maxTodoWidgetRows) + " rows"},
			source: "maxTodoWidgetRows",
		},
		{
			row:    "Tool intent title",
			want:   []string{strconv.Itoa(hubIntentBytes) + " bytes"},
			source: "hubIntentBytes",
		},
		{
			row:    "Tool arguments preview",
			want:   []string{sizeLabel(maxToolArgsBytes)},
			source: "maxToolArgsBytes",
		},
		{
			row:    "Input history",
			want:   []string{strconv.Itoa(maxInputHistory) + " entries"},
			source: "maxInputHistory",
		},
		{
			row:    "Minimum terminal size",
			want:   []string{strconv.Itoa(minWidth) + "×" + strconv.Itoa(minHeight)},
			source: "minWidth, minHeight",
		},
		{
			row:    "Frame coalescing",
			want:   []string{millisLabel(coalesceDelay)},
			source: "coalesceDelay",
		},
		{
			row:    "`-ui-json` frame settle",
			want:   []string{millisLabel(headlessSettle)},
			source: "headlessSettle",
		},
		{
			row:    "Mouse wheel",
			want:   []string{strconv.Itoa(mouseWheelLines) + " lines per notch"},
			source: "mouseWheelLines",
		},
		{
			row:    "Display queue",
			want:   []string{strconv.Itoa(displayQueueSize) + " events"},
			source: "displayQueueSize",
		},
		{
			row:    "Steering queue",
			want:   []string{strconv.Itoa(steeringQueueSize) + " lines"},
			source: "steeringQueueSize",
		},
		{
			row: "Live child view",
			want: []string{
				strconv.Itoa(displayQueueSize) + "-event",
				millisLabel(coalesceDelay),
			},
			source: "displayQueueSize, coalesceDelay",
		},
		{
			row:    "Slash-command menu",
			want:   []string{strconv.Itoa(maxSlashSuggestions) + " rows"},
			source: "maxSlashSuggestions",
		},
		{
			row:    "`-ui-json` command line",
			want:   []string{sizeLabel(maxCommandLine)},
			source: "maxCommandLine",
		},
		{
			row:    "`-ui-json` text/paste",
			want:   []string{sizeLabel(maxProtocolText) + " per command"},
			source: "maxProtocolText",
		},
		{
			row: "`-ui-json` frame size",
			want: []string{
				strconv.Itoa(MinUISizeWidth) + "×" + strconv.Itoa(MinUISizeHeight) +
					"–" + strconv.Itoa(MaxUISizeWidth) + "×" + strconv.Itoa(MaxUISizeHeight),
			},
			source: "MinUISizeWidth, MinUISizeHeight, MaxUISizeWidth, MaxUISizeHeight",
		},
		{
			row: "`-ui-json` wait timeout",
			want: []string{
				countLabel(defaultWaitTimeoutMS) + " ms default",
				countLabel(maxWaitTimeoutMS) + " ms max",
			},
			source: "defaultWaitTimeoutMS, maxWaitTimeoutMS",
		},
		{
			row:    "`-ui-json` frame line",
			want:   []string{sizeLabel(maxFrameLine)},
			source: "maxFrameLine",
		},
		{
			row: "`-ui-json` style spans",
			want: []string{
				countLabel(maxFrameStyles) + " or",
				sizeLabel(maxFrameStyleBytes) + " encoded",
			},
			source: "maxFrameStyles, maxFrameStyleBytes",
		},
		{
			row:    "`-ui-json` snapshot",
			want:   []string{sizeLabel(maxSnapshotPayload) + " SVG payload"},
			source: "maxSnapshotPayload",
		},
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

// docRow is one table row: its first cell and its value cell.
type docRow struct {
	label string
	value string
}

// sectionTable returns every table row under the heading whose text starts
// with heading, up to the next heading.
func sectionTable(doc, heading string) []docRow {
	var rows []docRow
	in := false
	for line := range strings.Lines(doc) {
		switch {
		case strings.HasPrefix(line, "#"):
			in = strings.HasPrefix(line, heading)
			continue
		case !in || !strings.HasPrefix(line, "|"):
			continue
		}
		cells := strings.Split(line, "|")
		if len(cells) < 3 {
			continue
		}
		label := strings.TrimSpace(cells[1])
		if label == "" || label == "Limit" || label == "Cap" || strings.HasPrefix(label, "---") {
			continue
		}
		rows = append(rows, docRow{label: label, value: strings.TrimSpace(cells[2])})
	}
	return rows
}

func hasRow(rows []docRow, label string) bool {
	for _, row := range rows {
		if row.label == label {
			return true
		}
	}
	return false
}

// requireUniqueRows fails when two table rows in §1 or §2 share a label.
// tableValue returns the first match, so a duplicate would check one row and
// leave the other unbound.
func requireUniqueRows(t *testing.T, doc string) {
	t.Helper()
	seen := make(map[string]bool)
	for _, section := range []string{"## 1. ", "## 2. "} {
		for _, row := range sectionTable(doc, section) {
			if seen[row.label] {
				t.Errorf("docs/limits.md: table row %q appears more than once; give the rows distinct labels", row.label)
			}
			seen[row.label] = true
		}
	}
}

func hasDigit(s string) bool {
	for i := 0; i < len(s); i++ {
		if isDigit(s[i]) {
			return true
		}
	}
	return false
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

// millisLabel formats a duration in whole milliseconds.
func millisLabel(d time.Duration) string {
	return strconv.Itoa(int(d/time.Millisecond)) + " ms"
}
