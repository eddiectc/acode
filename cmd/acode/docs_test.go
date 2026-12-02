package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eddiectc/acode/internal/tui"
	"github.com/eddiectc/aharness/model"
	"github.com/eddiectc/aharness/tools"
)

// documentedNumber binds one numeric row in docs/limits.md to the constants
// that define it. The config rows have a value cell built only from constants,
// so the whole cell is compared.
type documentedNumber struct {
	row    string
	want   string
	source string
}

func TestDocumentedConfigNumbers(t *testing.T) {
	t.Parallel()
	doc := readDocsFile(t, "../../docs/limits.md")
	if maxWorkspaceInstructionsBytes%(1<<10) != 0 {
		t.Fatalf("maxWorkspaceInstructionsBytes = %d is not a whole KiB; update the documented value and this check", maxWorkspaceInstructionsBytes)
	}
	cases := []documentedNumber{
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
			row:    "Workspace instructions",
			want:   fmt.Sprintf("%d KiB", maxWorkspaceInstructionsBytes/(1<<10)),
			source: "maxWorkspaceInstructionsBytes",
		},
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
}

// TestDocumentedSecrets requires every masked setting to be named in the one
// limits.md row that documents masking, so a new secret cannot land with half
// a reference.
func TestDocumentedSecrets(t *testing.T) {
	t.Parallel()
	doc := readDocsFile(t, "../../docs/limits.md")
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
