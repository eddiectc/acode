package tui

import tea "charm.land/bubbletea/v2"

func (m *App) openHelpOverlay() tea.Cmd {
	m.overlay.push(OverlayHelp)
	m.overlay.help = m.helpOverlayLines(m.uiTheme())
	m.overlay.resize(m, m.width, m.height)
	return nil
}

// helpOverlayLines renders the help body for one palette. It is rebuilt when a
// live theme change repaints the open overlays.
func (m *App) helpOverlayLines(t uiTheme) []string {
	lines := []string{t.label.Render("commands")}
	lines = append(lines, slashCommandHelpLines()...)
	lines = append(lines,
		"",
		t.label.Render("keys"),
		"",
		"Enter            submit the composer (steers a run or a focused child)",
		"Esc              close overlay, clear composer, or interrupt the operation",
		"Ctrl-C           first interrupt, second cancel the run",
		"Ctrl-D           quit (cancels an active run)",
		"Ctrl-L           full repaint",
		"Ctrl-U           clear the composer",
		"Ctrl-A / Ctrl-E  composer start / end",
		"Ctrl-W / Ctrl-K  delete previous word / to end",
		"Up / Down        input history",
		"PgUp / PgDn      scroll the transcript (mouse wheel also scrolls)",
		"Ctrl-R           toggle rich/raw rendering",
		"Ctrl-T           table overlay",
		"Ctrl-G           image viewer",
		"Ctrl-P           model picker (idle)",
		"Ctrl-O           file picker (idle)",
		"F1               help; Ctrl-X details",
		"F2               thinking effort picker (idle)",
		"F3               expand/collapse thinking and tool blocks",
		"F4               edit the composer in $VISUAL/$EDITOR (idle)",
		"",
		t.dim.Render("Slash commands: Up/Down select, Tab complete, Enter run."),
		t.dim.Render("Esc dismisses the menu; unknown /text is sent as a message."),
		"",
		t.dim.Render("Mouse: the wheel scrolls the transcript or the top overlay."),
		t.dim.Render("The app receives clicks and drags, so selecting text needs the"),
		t.dim.Render("terminal's bypass: hold Shift while dragging (Option-drag in"),
		t.dim.Render("iTerm2). Paste with Ctrl+Shift+V or Shift+middle-click."),
	)
	return lines
}
