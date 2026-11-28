package tui

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/table"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// tableOverlay renders the most recent markdown table.
type tableOverlay struct {
	table  table.Model
	data   *tableData
	xoff   int
	width  int
	height int
}

func (m *App) openTableOverlay() tea.Cmd {
	data := m.latestTable()
	if data == nil {
		m.notice = "no markdown table in the transcript"
		return nil
	}
	t := m.uiTheme()
	cols := make([]table.Column, len(data.headers))
	for i, header := range data.headers {
		w := ansi.StringWidth(header)
		for _, row := range data.rows {
			if i < len(row) {
				w = max(w, ansi.StringWidth(row[i]))
			}
		}
		cols[i] = table.Column{Title: header, Width: min(max(4, w+2), maxTableColumnLen)}
	}
	rows := make([]table.Row, len(data.rows))
	for i, row := range data.rows {
		cells := make([]string, len(cols))
		copy(cells, row)
		rows[i] = table.Row(cells)
	}
	tbl := table.New(
		table.WithColumns(cols),
		table.WithRows(rows),
		table.WithFocused(true),
		table.WithStyles(table.Styles{
			Header:   t.label,
			Cell:     lipgloss.NewStyle().Padding(0, 1),
			Selected: lipgloss.NewStyle().Reverse(true),
		}),
	)
	m.overlay.table = &tableOverlay{table: tbl, data: data}
	m.overlay.push(OverlayTable)
	m.overlay.resize(m, m.width, m.height)
	return nil
}

func (to *tableOverlay) resize(width, height int) {
	to.width = width
	to.height = height
	to.table.SetWidth(width)
	to.table.SetHeight(max(3, height-1))
}

func (to *tableOverlay) update(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.Keystroke() {
	case "left", "h":
		to.xoff = max(0, to.xoff-4)
		return nil
	case "right", "l":
		to.xoff += 4
		return nil
	case "home":
		to.xoff = 0
		return nil
	}
	updated, cmd := to.table.Update(msg)
	to.table = updated
	return cmd
}

func (to *tableOverlay) wheel(up bool) {
	if up {
		to.table.MoveUp(mouseWheelLines)
		return
	}
	to.table.MoveDown(mouseWheelLines)
}

func (to *tableOverlay) view(width, height int) string {
	lines := strings.Split(to.table.View(), "\n")
	if len(lines) > height-1 {
		lines = lines[:height-1]
	}
	for i := range lines {
		lines[i] = ansi.Cut(lines[i], to.xoff, to.xoff+width)
	}
	hint := fmt.Sprintf("←/→ scroll · position %d · %d rows", to.xoff, len(to.data.rows))
	if len(lines) == 0 {
		return hint
	}
	return fitLines(strings.Join(lines, "\n")+"\n"+hint, width, height)
}

func (m *App) latestTable() *tableData {
	for _, v := range slices.Backward(m.items) {
		if v.kind == itemAssistant {
			if table := parseLastTable(v.text); table != nil {
				return table
			}
		}
	}
	return nil
}
