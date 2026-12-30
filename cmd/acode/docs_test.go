package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eddiectc/acode/internal/tui"
	"github.com/eddiectc/aharness/model"
	"github.com/eddiectc/aharness/tools"
)

// documentedNumber binds one numeric row in docs/limits.md to the constants
// that define it. The host rows have a value cell built only from constants,
// so the whole cell is compared.
type documentedNumber struct {
	row    string
	want   string
	source string
}

// TestDocumentedHostNumbers checks every limits.md number whose constant lives
// in this package, in §1 and in the §2 resume picker.
func TestDocumentedHostNumbers(t *testing.T) {
	t.Parallel()
	doc := readDocsFile(t, "../../docs/limits.md")
	requireUniqueRows(t, doc)
	cases := documentedHostNumbers()
	if maxWorkspaceInstructionsBytes%(1<<10) != 0 {
		t.Fatalf("maxWorkspaceInstructionsBytes = %d is not a whole KiB; update the documented value and this check", maxWorkspaceInstructionsBytes)
	}
	for _, tc := range cases {
		value, ok := tableValue(doc, tc.row)
		if !ok {
			t.Errorf("docs/limits.md: no table row %q", tc.row)
			continue
		}
		if value != tc.want {
			t.Errorf("docs/limits.md row %q: value %q, want %q (from %s)", tc.row, value, tc.want, tc.source)
		}
	}
	// The -http-timeout row notes the SDK stream idle bound by value; bind
	// the number so a change to model.DefaultStreamIdleTimeout cannot let
	// the page drift.
	if model.DefaultStreamIdleTimeout%time.Minute != 0 {
		t.Fatalf("model.DefaultStreamIdleTimeout = %v is not a whole number of minutes; update the documented value and this check", model.DefaultStreamIdleTimeout)
	}
	idle, ok := tableRow(doc, "`-http-timeout`")
	if !ok {
		t.Fatalf("docs/limits.md: no table row %q", "`-http-timeout`")
	}
	if want := fmt.Sprintf("%d minutes without data", int(model.DefaultStreamIdleTimeout/time.Minute)); !strings.Contains(idle, want) {
		t.Errorf("docs/limits.md row %q: lacks %q (from model.DefaultStreamIdleTimeout)", "`-http-timeout`", want)
	}
}

func documentedHostNumbers() []documentedNumber {
	return []documentedNumber{
		{
			row:    "`-max-turns`",
			want:   fmt.Sprintf("%d (unlimited)", defaultMaxTurns),
			source: "defaultMaxTurns",
		},
		{
			row:    "`-max-total-tokens`",
			want:   fmt.Sprintf("%d (unlimited)", defaultMaxTotalTokens),
			source: "defaultMaxTotalTokens",
		},
		{
			row:    "`-session-timeout`",
			want:   fmt.Sprintf("%d (none)", int(defaultSessionTimeout/time.Second)),
			source: "defaultSessionTimeout",
		},
		{
			row:    "`-model-timeout`",
			want:   fmt.Sprintf("%d (none)", int(defaultModelTimeout/time.Second)),
			source: "defaultModelTimeout",
		},
		{
			row:    "`-http-timeout`",
			want:   fmt.Sprintf("%d minutes", int(model.DefaultHTTPTimeout/time.Minute)),
			source: "model.DefaultHTTPTimeout",
		},
		{
			row:    "`-catalog-timeout`",
			want:   fmt.Sprintf("%d seconds", int(model.CatalogRequestTimeout/time.Second)),
			source: "model.CatalogRequestTimeout",
		},
		{
			row:    "Web request timeout",
			want:   fmt.Sprintf("%d seconds, max %d", int(tools.WebTimeoutDefault/time.Second), int(tools.WebTimeoutMax/time.Second)),
			source: "tools.WebTimeoutDefault, tools.WebTimeoutMax",
		},
		{
			row:    "SearXNG base URL",
			want:   sizeLabel(tools.MaxSearchURLBytes),
			source: "tools.MaxSearchURLBytes",
		},
		{
			row:    "Web provider endpoint",
			want:   sizeLabel(tools.MaxWebURLBytes),
			source: "tools.MaxWebURLBytes",
		},
		{
			row:    "Web provider key",
			want:   sizeLabel(tools.MaxWebKeyBytes),
			source: "tools.MaxWebKeyBytes",
		},
		{
			row:    "Image generation endpoint",
			want:   sizeLabel(tools.MaxImageEndpointBytes),
			source: "tools.MaxImageEndpointBytes",
		},
		{
			row:    "Image generation model",
			want:   sizeLabel(tools.MaxImageModelBytes),
			source: "tools.MaxImageModelBytes",
		},
		{
			row:    "Image generation key",
			want:   sizeLabel(tools.MaxImageKeyBytes),
			source: "tools.MaxImageKeyBytes",
		},
		{
			row:    "Image generation timeout",
			want:   fmt.Sprintf("%d seconds, max %d", int(tools.ImageTimeoutDefault/time.Second), int(tools.ImageTimeoutMax/time.Second)),
			source: "tools.ImageTimeoutDefault, tools.ImageTimeoutMax",
		},
		{
			row:    "Model generation endpoint",
			want:   sizeLabel(tools.MaxModelGenerationEndpointBytes),
			source: "tools.MaxModelGenerationEndpointBytes",
		},
		{
			row:    "Model generation model",
			want:   sizeLabel(tools.MaxModelGenerationModelBytes),
			source: "tools.MaxModelGenerationModelBytes",
		},
		{
			row:    "Model generation key",
			want:   sizeLabel(tools.MaxModelGenerationKeyBytes),
			source: "tools.MaxModelGenerationKeyBytes",
		},
		{
			row:    "Model generation timeout",
			want:   fmt.Sprintf("%d seconds, max %d", int(tools.ModelGenerationTimeoutDefault/time.Second), int(tools.ModelGenerationTimeoutMax/time.Second)),
			source: "tools.ModelGenerationTimeoutDefault, tools.ModelGenerationTimeoutMax",
		},
		{
			row:    "Workspace instructions",
			want:   fmt.Sprintf("%d KiB", maxWorkspaceInstructionsBytes/(1<<10)),
			source: "maxWorkspaceInstructionsBytes",
		},
		{
			row:    "Provider models file",
			want:   sizeLabel(maxProviderModelsFileBytes),
			source: "maxProviderModelsFileBytes",
		},
		{
			row:    "Resume picker sessions / head",
			want:   fmt.Sprintf("%d per workspace / %d events", maxPreviousSessions, sessionHeadEvents),
			source: "maxPreviousSessions, sessionHeadEvents",
		},
	}
}

// TestDocumentedHostCoverage requires every §1 row whose value cell states a
// number to be bound to a constant or named with the reason it cannot be, so a
// new flag default or cap cannot land with no check behind it. The web-render
// rows are bound in internal/render and the steering cap in internal/tui; the
// SDK caps have no exported constant to compare against.
func TestDocumentedHostCoverage(t *testing.T) {
	t.Parallel()
	doc := readDocsFile(t, "../../docs/limits.md")
	requireUniqueRows(t, doc)
	bound := make(map[string]bool)
	for _, tc := range documentedHostNumbers() {
		bound[tc.row] = true
	}
	unbound := hostUnboundRows()
	rows := sectionTable(doc, "## 1. ")
	if len(rows) == 0 {
		t.Fatal("docs/limits.md: no §1 table rows found")
	}
	for _, row := range rows {
		if !hasDigit(row.value) || bound[row.label] {
			continue
		}
		if reason := unbound[row.label]; reason == "" {
			t.Errorf("docs/limits.md §1 row %q states a number and has no check; bind it in documentedHostNumbers or name the reason in hostUnboundRows", row.label)
		}
	}
	for row, reason := range unbound {
		if reason == "" {
			t.Errorf("docs/limits.md §1 row %q is listed without a reason", row)
		}
		if bound[row] {
			t.Errorf("docs/limits.md §1 row %q is both bound and listed as unbound", row)
		}
		if !hasRow(rows, row) {
			t.Errorf("docs/limits.md §1 has no row %q; drop the unbound entry", row)
		}
	}
}

// hostUnboundRows names the §1 rows whose number this package does not define,
// with the reason. A row leaves this map by being bound above.
func hostUnboundRows() map[string]string {
	return map[string]string{
		"`-max-context-tokens`": "the flag default is the Go zero value, which the page states as unset; no named constant",
		"`-max-output-tokens`":  "the flag default is the Go zero value, which the page states as unset; no named constant",
		"Session selection":     "UUIDv7 is the ID format the SDK generates, not a cap",
		"Steering message":      "bound by TestDocumentedTUINumbers in internal/tui against maxSubmissionBytes",
		"Web render endpoint":   "bound by TestDocumentedRenderNumbers in internal/render against maxURLBytes",
		"Web render key":        "bound by TestDocumentedRenderNumbers in internal/render against maxKeyBytes",
		"Web render timeout":    "bound by TestDocumentedRenderNumbers in internal/render against DefaultTimeout and MaxTimeout",
	}
}

// TestDocumentedSecrets requires every masked setting to be named in the one
// limits.md row that documents masking, so a new secret cannot land with half
// a reference.
func TestDocumentedSecrets(t *testing.T) {
	t.Parallel()
	doc := readDocsFile(t, "../../docs/limits.md")
	requireUniqueRows(t, doc)
	row, ok := tableRow(doc, "Config settings editor")
	if !ok {
		t.Fatal("docs/limits.md: no Config settings editor row")
	}
	if !strings.Contains(row, "masked") {
		t.Fatal("docs/limits.md: the Config settings editor row no longer documents masking")
	}
	secrets := 0
	for _, def := range configSettingDefs() {
		if def.kind != tui.SettingSecret {
			continue
		}
		secrets++
		if !strings.Contains(row, "`"+def.key+"`") {
			t.Errorf("docs/limits.md: masked row does not name SettingSecret %q", def.key)
		}
	}
	if secrets == 0 {
		t.Fatal("configSettingDefs has no SettingSecret; the coverage check would pass vacuously")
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

// tableRow returns the whole table row whose first cell is label.
func tableRow(doc, label string) (string, bool) {
	for line := range strings.Lines(doc) {
		cells := strings.Split(line, "|")
		if len(cells) < 4 || strings.TrimSpace(cells[1]) != label {
			continue
		}
		return strings.TrimSpace(line), true
	}
	return "", false
}

// docRow is one table row: its first cell and its value cell.
type docRow struct {
	label string
	value string
}

// sectionTable returns every table row under the heading whose text starts
// with heading, up to the next heading. §1 ends at its own §1.1 subsection.
func sectionTable(doc, heading string) []docRow {
	var rows []docRow
	in := false
	for line := range strings.Lines(doc) {
		if strings.HasPrefix(line, "#") {
			in = strings.HasPrefix(line, heading)
			continue
		}
		if !in || !strings.HasPrefix(line, "|") {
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
		if s[i] >= '0' && s[i] <= '9' {
			return true
		}
	}
	return false
}

// sizeLabel formats a byte count the way limits.md writes it: whole MiB, whole
// KiB, or bytes. A value that is not a whole KiB fails its row rather than
// rounding, so the page and this helper are fixed together.
func sizeLabel(bytes int) string {
	switch {
	case bytes%(1<<20) == 0:
		return strconv.Itoa(bytes>>20) + " MiB"
	case bytes%(1<<10) == 0:
		return strconv.Itoa(bytes>>10) + " KiB"
	default:
		return strconv.Itoa(bytes) + " bytes"
	}
}
