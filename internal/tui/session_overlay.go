package tui

import (
	"strings"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
)

// sessionOverlay is the /resume picker. Rows are previous sessions recorded
// for the current workspace, newest first.
type sessionOverlay struct {
	list   list.Model
	width  int
	height int
}

type sessionItem struct {
	choice PreviousSession
}

func (si sessionItem) Title() string {
	if summary := SanitizeLine(si.choice.Summary); summary != "" {
		return summary
	}
	return "session " + shortSessionID(si.choice.ID)
}

func (si sessionItem) Description() string {
	parts := []string{shortSessionID(si.choice.ID)}
	if !si.choice.Modified.IsZero() {
		parts = append(parts, si.choice.Modified.UTC().Format("2006-01-02 15:04"))
	}
	if modelName := SanitizeLine(si.choice.Model); modelName != "" {
		parts = append(parts, modelName)
	}
	return strings.Join(parts, " · ")
}

func (si sessionItem) FilterValue() string {
	return strings.Join([]string{SanitizeLine(si.choice.Summary), SanitizeLine(si.choice.Model), si.choice.ID}, " ")
}

func sessionItems(choices []PreviousSession) []list.Item {
	items := make([]list.Item, len(choices))
	for i, choice := range choices {
		items[i] = sessionItem{choice: choice}
	}
	return items
}

func (m *App) openResumeOverlay() tea.Cmd {
	if m.run.active {
		m.notice = "session switching is disabled while a run is active"
		return nil
	}
	manager, ok := m.host.(SessionManager)
	if !ok {
		m.notice = "session switching is unavailable"
		return nil
	}
	choices, err := manager.ListSessions()
	if err != nil {
		m.notice = "list sessions: " + CapText(SanitizeLine(err.Error()), 512)
		return nil
	}
	if len(choices) == 0 {
		m.notice = "no previous sessions in this workspace"
		return nil
	}
	sl := list.New(sessionItems(choices), list.NewDefaultDelegate(), 40, 8)
	m.themeList(&sl)
	sl.SetShowFilter(true)
	sl.SetShowStatusBar(false)
	sl.SetShowHelp(false)
	sl.SetShowPagination(false)
	sl.Title = "previous sessions in this workspace"
	m.overlay.session = &sessionOverlay{list: sl}
	m.overlay.push(OverlaySession)
	m.overlay.resize(m, m.width, m.height)
	return nil
}

func (so *sessionOverlay) insertFilter(text string) {
	so.list.SetFilteringEnabled(true)
	so.list.SetFilterText(so.list.FilterInput.Value() + text)
}

func (so *sessionOverlay) resize(width, height int) {
	so.width, so.height = width, height
	so.list.SetSize(width, max(1, height-1))
}

func (so *sessionOverlay) view() string {
	return strings.Join([]string{so.list.View(), "Enter resume · Esc close"}, "\n")
}

func (so *sessionOverlay) wheel(up bool) { wheelList(&so.list, up) }

func (so *sessionOverlay) update(m *App, msg tea.KeyPressMsg) tea.Cmd {
	if msg.Keystroke() == "enter" {
		item, ok := so.list.SelectedItem().(sessionItem)
		if !ok {
			return nil
		}
		return m.resumeSession(item.choice.ID)
	}
	updated, cmd := so.list.Update(msg)
	so.list = updated
	return cmd
}
