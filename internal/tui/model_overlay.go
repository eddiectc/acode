package tui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"

	"github.com/eddiectc/aharness/agent"
	"github.com/eddiectc/aharness/model"
)

// modelOverlay is the catalog-backed model picker.
type modelOverlay struct {
	list       list.Model
	refreshing bool
	width      int
	height     int
}

const offlineSwitchNotice = "model switching is unavailable until the catalog loads; Ctrl-R retries"

type modelItem struct {
	choice  ModelChoice
	current bool
}

func (mi modelItem) Title() string {
	title := mi.name()
	if mi.current {
		title += " (current)"
	}
	return title
}

func (mi modelItem) name() string {
	if name := SanitizeLine(mi.choice.Name); name != "" {
		return name
	}
	return SanitizeLine(mi.choice.ID)
}

func (mi modelItem) Description() string {
	parts := []string{
		SanitizeLine(mi.choice.ID),
		SanitizeLine(string(mi.choice.Dialect)),
		fmt.Sprintf("ctx %d", max(0, mi.choice.ContextWindow)),
		fmt.Sprintf("in %d", max(0, mi.choice.InputLimit)),
		"out " + modelOutputLimit(mi.choice.OutputLimit),
		effortDescription(mi.choice.ReasoningEfforts),
	}
	if status := SanitizeLine(mi.choice.Status); status != "" {
		parts = append(parts, status)
	}
	if mi.choice.Translated {
		parts = append(parts, "translated")
	}
	return strings.Join(parts, " · ")
}

// effortDescription renders the model's advertised effort values for a picker
// row, or a dash when the model has no effort control.
func effortDescription(values []string) string {
	cleaned := make([]string, 0, len(values))
	for _, value := range values {
		if value = SanitizeLine(value); value != "" {
			cleaned = append(cleaned, value)
		}
	}
	if len(cleaned) == 0 {
		return "effort -"
	}
	return "effort " + strings.Join(cleaned, "/")
}

func (mi modelItem) FilterValue() string {
	return SanitizeLine(mi.choice.ID + " " + mi.choice.Name)
}

func modelOutputLimit(limit int) string {
	if limit <= 0 {
		return "-"
	}
	return fmt.Sprintf("%d", limit)
}

func modelItems(choices []ModelChoice, currentID string) []list.Item {
	items := make([]list.Item, len(choices))
	for i, choice := range choices {
		items[i] = modelItem{choice: choice, current: choice.ID == currentID}
	}
	return items
}

func (m *App) currentModelID() string {
	if m.nextModel != "" {
		return m.nextModel
	}
	return m.info.Model
}

func (m *App) openModelOverlay() tea.Cmd {
	if m.run.active {
		m.notice = "the model picker is disabled while a run is active"
		return nil
	}
	if len(m.models) == 0 {
		m.notice = "no models available"
		return nil
	}
	switchable := false
	for _, choice := range m.models {
		if choice.Switchable {
			switchable = true
			break
		}
	}
	if !switchable {
		m.notice = offlineSwitchNotice
	}
	items := modelItems(m.models, m.currentModelID())
	ml := list.New(items, list.NewDefaultDelegate(), 40, 8)
	m.themeList(&ml)
	current := 0
	for i, choice := range m.models {
		if choice.ID == m.currentModelID() {
			current = i
			break
		}
	}
	ml.Select(current)
	ml.SetShowFilter(true)
	ml.SetShowStatusBar(false)
	ml.SetShowHelp(false)
	ml.SetShowPagination(false)
	ml.Title = "model for the next run"
	mo := &modelOverlay{list: ml}
	m.overlay.model = mo
	m.overlay.push(OverlayModel)
	m.overlay.resize(m, m.width, m.height)
	return nil
}

func (mo *modelOverlay) insertFilter(text string) {
	mo.list.SetFilteringEnabled(true)
	mo.list.SetFilterText(mo.list.FilterInput.Value() + text)
}

func (mo *modelOverlay) resize(width, height int) {
	mo.width, mo.height = width, height
	// Reserve the last line for the refresh/selection footer.
	mo.list.SetSize(width, max(1, height-1))
}

func (mo *modelOverlay) view() string {
	footer := "Ctrl-R refresh · Enter select · Esc close"
	if mo.refreshing {
		footer = "refreshing models…"
	}
	return strings.Join([]string{mo.list.View(), footer}, "\n")
}

func (mo *modelOverlay) wheel(up bool) { wheelList(&mo.list, up) }

func (mo *modelOverlay) update(m *App, msg tea.KeyPressMsg) tea.Cmd {
	if msg.Keystroke() == "enter" {
		item, ok := mo.list.SelectedItem().(modelItem)
		if !ok {
			return nil
		}
		return m.chooseModel(item.choice)
	}
	updated, cmd := mo.list.Update(msg)
	mo.list = updated
	return cmd
}

// currentModelChoice returns the picker metadata for the effective model.
func (m *App) currentModelChoice() (ModelChoice, bool) {
	id := m.currentModelID()
	if id == "" {
		return ModelChoice{}, false
	}
	for _, choice := range m.models {
		if choice.ID == id {
			return choice, true
		}
	}
	return ModelChoice{}, false
}

// chooseModel applies a picker selection for the next run. A choice that the
// host marked unswitchable is the offline recorded-model fallback: it stays
// visible but can never replace the current model.
func (m *App) chooseModel(choice ModelChoice) tea.Cmd {
	if !choice.Switchable {
		m.notice = offlineSwitchNotice
		return nil
	}
	selected := choice
	warning := ""
	if selector, ok := m.host.(ModelSelector); ok {
		resolved, err := selector.SelectModel(choice.ID)
		if err != nil {
			m.notice = "select model: " + CapText(SanitizeLine(err.Error()), 512)
			return nil
		}
		selected = resolved
		if provider, ok := m.host.(ModelWarningProvider); ok {
			warning = provider.TakeModelWarning()
		}
		// The host resolved the effective limit, which can be clamped below
		// the catalog window; the header ratio updates immediately even though
		// the selection applies to the next run only.
		if info := m.host.Info(); info.ContextLimit > 0 {
			m.info.ContextLimit = info.ContextLimit
		}
	} else if selected.ContextWindow > 0 {
		// A host without the optional selector cannot know a clamped limit.
		m.info.ContextLimit = selected.ContextWindow
	}
	m.nextModel = selected.ID
	m.nextDialect = selected.Dialect
	cleared := ""
	if m.nextEffort != "" && !slices.Contains(selected.ReasoningEfforts, m.nextEffort) {
		cleared = m.nextEffort
		m.nextEffort = ""
	}
	m.notice = "model for the next run: " + SanitizeLine(selected.ID)
	if selected.Status == "deprecated" {
		m.notice += " (deprecated)"
	}
	if warning != "" {
		m.notice += "; " + CapText(SanitizeLine(warning), 512)
	}
	if cleared != "" {
		text := "thinking effort " + `"` + effortLabel(cleared) + `"` + " cleared: model " +
			SanitizeLine(selected.ID) + " does not advertise it; using the provider default"
		m.notice += "; " + CapText(text, 512)
		m.emit(EventNotice{Kind: string(agent.NoticeWarning), Text: text})
	}
	m.emit(EventModelChanged{
		Model:          selected.ID,
		Dialect:        string(selected.Dialect),
		ThinkingEffort: m.nextEffort,
	})
	m.closeOverlay()
	return nil
}

// refreshModelCatalog starts one explicit catalog refresh through the optional
// host capability. The request is canceled when the picker closes, and a
// result whose sequence no longer matches is discarded.
func (m *App) refreshModelCatalog() tea.Cmd {
	mo := m.overlay.model
	if mo == nil || mo.refreshing {
		return nil
	}
	refresher, ok := m.host.(ModelRefresher)
	if !ok {
		m.notice = "model refresh is unavailable"
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.refreshSeq++
	seq := m.refreshSeq
	m.refreshCancel = cancel
	mo.refreshing = true
	return func() tea.Msg {
		choices, err := refresher.RefreshModels(ctx)
		return modelRefreshMsg{seq: seq, choices: choices, err: err}
	}
}

// cancelModelRefresh invalidates any in-flight refresh and releases its
// context. Results that arrive later fail the sequence check in
// handleModelRefresh.
func (m *App) cancelModelRefresh() {
	m.refreshSeq++
	if m.refreshCancel != nil {
		m.refreshCancel()
		m.refreshCancel = nil
	}
	if m.overlay.model != nil {
		m.overlay.model.refreshing = false
	}
}

func (m *App) handleModelRefresh(msg modelRefreshMsg) {
	mo := m.overlay.model
	if mo == nil || msg.seq != m.refreshSeq {
		return
	}
	m.refreshSeq++
	if m.refreshCancel != nil {
		m.refreshCancel()
		m.refreshCancel = nil
	}
	mo.refreshing = false
	if msg.err != nil {
		if len(msg.choices) > 0 && errors.Is(msg.err, model.ErrCatalogCache) {
			// The fetch succeeded but persisting the cache failed. Use the
			// refreshed in-memory catalog and report the failure.
			m.models = msg.choices
			mo.replaceItems(m, msg.choices)
		}
		m.notice = "refresh models: " + CapText(SanitizeLine(msg.err.Error()), 512)
		return
	}
	m.models = msg.choices
	mo.replaceItems(m, msg.choices)
	m.notice = fmt.Sprintf("refreshed %d models", len(msg.choices))
}

// replaceItems swaps the picker entries in place, preserving the filter text
// and the highlighted model ID when the refreshed catalog still has it.
func (mo *modelOverlay) replaceItems(m *App, choices []ModelChoice) {
	filter := mo.list.FilterInput.Value()
	state := mo.list.FilterState()
	selectedID := ""
	if item, ok := mo.list.SelectedItem().(modelItem); ok {
		selectedID = item.choice.ID
	}
	// SetItems only returns an async filter command; an active filter is
	// recomputed synchronously by SetFilterText below, and an unfiltered list
	// needs no filtered slice.
	_ = mo.list.SetItems(modelItems(choices, m.currentModelID()))
	if state != list.Unfiltered {
		mo.list.SetFilterText(filter)
	}
	mo.selectModel(selectedID)
}

// selectModel highlights the retained model ID, or the first switchable entry
// in the current filter when it disappeared. It falls back to the first
// visible entry when no visible entry is switchable.
func (mo *modelOverlay) selectModel(id string) {
	visible := mo.list.VisibleItems()
	firstUsable := -1
	for i, item := range visible {
		entry, ok := item.(modelItem)
		if !ok {
			continue
		}
		if entry.choice.ID == id {
			mo.list.Select(i)
			return
		}
		if firstUsable < 0 && entry.choice.Switchable {
			firstUsable = i
		}
	}
	if firstUsable < 0 && len(visible) > 0 {
		firstUsable = 0
	}
	if firstUsable >= 0 {
		mo.list.Select(firstUsable)
	}
}
