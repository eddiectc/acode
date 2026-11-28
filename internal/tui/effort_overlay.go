package tui

import (
	"strings"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
)

// effortLabel renders an effective thinking effort, with the empty value
// spelled out as the provider default.
func effortLabel(value string) string {
	if value == "" {
		return "provider default"
	}
	return SanitizeLine(value)
}

// effortOverlay is the next-run thinking effort picker. The first row always
// means provider default; the remaining rows are the effective model's
// advertised values in catalog order.
type effortOverlay struct {
	list   list.Model
	width  int
	height int
}

type effortItem struct {
	value string // empty selects the provider default
}

func (ei effortItem) Title() string { return effortLabel(ei.value) }

func (ei effortItem) Description() string {
	if ei.value == "" {
		return "send no reasoning effort field"
	}
	return "reasoning effort " + SanitizeLine(ei.value)
}

func (ei effortItem) FilterValue() string { return effortLabel(ei.value) }

func (m *App) openEffortOverlay() tea.Cmd {
	if m.run.active {
		m.notice = "the thinking effort picker is disabled while a run is active"
		return nil
	}
	choice, ok := m.currentModelChoice()
	if !ok || len(choice.ReasoningEfforts) == 0 {
		if id := SanitizeLine(m.currentModelID()); id != "" {
			m.notice = "model " + id + " advertises no effort levels"
		} else {
			m.notice = "the current model advertises no effort levels"
		}
		return nil
	}
	items := make([]list.Item, 0, len(choice.ReasoningEfforts)+1)
	items = append(items, effortItem{})
	selected := 0
	for _, value := range choice.ReasoningEfforts {
		items = append(items, effortItem{value: value})
		if value == m.nextEffort {
			selected = len(items) - 1
		}
	}
	el := list.New(items, list.NewDefaultDelegate(), 40, 8)
	m.themeList(&el)
	el.Select(selected)
	el.SetShowFilter(true)
	el.SetShowStatusBar(false)
	el.SetShowHelp(false)
	el.SetShowPagination(false)
	el.Title = "thinking effort for the next run"
	m.overlay.effort = &effortOverlay{list: el}
	m.overlay.push(OverlayEffort)
	m.overlay.resize(m, m.width, m.height)
	return nil
}

func (eo *effortOverlay) insertFilter(text string) {
	eo.list.SetFilteringEnabled(true)
	eo.list.SetFilterText(eo.list.FilterInput.Value() + text)
}

func (eo *effortOverlay) resize(width, height int) {
	eo.width, eo.height = width, height
	eo.list.SetSize(width, max(1, height-1))
}

func (eo *effortOverlay) view() string {
	return strings.Join([]string{eo.list.View(), "Enter select · Esc close"}, "\n")
}

func (eo *effortOverlay) wheel(up bool) { wheelList(&eo.list, up) }

func (eo *effortOverlay) update(m *App, msg tea.KeyPressMsg) tea.Cmd {
	if msg.Keystroke() == "enter" {
		item, ok := eo.list.SelectedItem().(effortItem)
		if !ok {
			return nil
		}
		return m.chooseEffort(item.value)
	}
	updated, cmd := eo.list.Update(msg)
	eo.list = updated
	return cmd
}

// chooseEffort applies an F2 selection to the next run only.
func (m *App) chooseEffort(value string) tea.Cmd {
	m.nextEffort = value
	text := "thinking effort for the next run: " + effortLabel(value)
	m.notice = text
	m.emit(EventNotice{Kind: "thinking_effort", Text: text})
	m.closeOverlay()
	return nil
}
