package tui

import (
	"fmt"

	tea "charm.land/bubbletea/v2"
)

func detailsSession(m *App) string {
	if m.headless {
		return "(hidden in -ui-json; the session log is the durable record)"
	}
	return SanitizeLine(m.info.SessionID)
}

func detailsTrace(m *App) string {
	if m.headless {
		return "(hidden in -ui-json)"
	}
	return SanitizeLine(m.info.TracePath)
}

func (m *App) openDetailsOverlay() tea.Cmd {
	m.overlay.push(OverlayDetails)
	m.overlay.help = m.detailsOverlayLines(m.uiTheme())
	m.overlay.resize(m, m.width, m.height)
	return nil
}

// detailsOverlayLines renders the details body for one palette. It is rebuilt
// when a live theme change repaints the open overlays.
func (m *App) detailsOverlayLines(t uiTheme) []string {
	lines := []string{
		t.label.Render("session"),
		"session:    " + detailsSession(m),
		"trace:      " + detailsTrace(m),
		"workspace:  " + SanitizeLine(m.info.Workspace),
		"model:      " + SanitizeLine(m.info.Model) + " (" + SanitizeLine(m.info.Dialect) + ")",
		"thinking effort: " + effortLabel(m.nextEffort),
		"turns:      " + formatTurnBudget(m.info.Turns, m.info.MaxTurns),
		"tokens:     " + formatTokenBudget(m.info.Usage.Total(), m.info.MaxTotalTokens),
		"ctx:        " + formatTokenBudget(m.info.ContextTokens, m.info.ContextLimit),
		"cost:       " + formatCostMicroUSD(m.info.CostMicroUSD, m.info.CostComplete),
		"run:        " + fmt.Sprintf("%d", m.run.number),
		"",
		t.label.Render("terminal"),
		"name:       " + SanitizeLine(m.opts.Terminal.Name),
		"version:    " + SanitizeLine(m.opts.Terminal.Version),
		"color:      " + SanitizeLine(m.colorProfile),
		"no-color:   " + fmt.Sprintf("%v", m.noColor),
		"images:     " + SanitizeLine(m.imageProtocol),
		"theme:      " + themeDisplay(m.effectiveTheme()),
	}
	if provider, ok := m.host.(DetailsProvider); ok {
		d := provider.Details()
		maxOutput := fmt.Sprintf("%d", d.MaxOutputTokens)
		if d.MaxOutputUnset {
			maxOutput = "unset"
		}
		lines = append(lines,
			"",
			t.label.Render("configuration"),
			"provider:   "+SanitizeLine(d.Provider),
			"base URL:   "+SanitizeLine(d.BaseURL),
			"prompt:     "+SanitizeLine(d.PromptVersion),
			"toolset:    "+SanitizeLine(d.ToolsetVersion),
			"harness:    "+SanitizeLine(d.HarnessVersion),
			"state dir:  "+SanitizeLine(d.StateDir),
			"max ctx:    "+fmt.Sprintf("%d", d.MaxContextTokens),
			"max output: "+maxOutput,
			"max turns:  "+formatMaxTurns(m.info.MaxTurns),
			"total tokens: "+formatMaxTokens(m.info.MaxTotalTokens),
			"run timeout:  "+formatTimeout(d.SessionTimeout),
			"model timeout: "+formatTimeout(d.ModelTimeout),
			"http timeout: "+formatTimeout(d.HTTPTimeout),
		)
	}
	return lines
}
