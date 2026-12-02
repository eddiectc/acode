package tui

import (
	"strings"

	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/table"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// maxOverlayStack bounds how many overlays stay open beneath the top one. A
// deeper push closes the oldest.
const maxOverlayStack = 4

// overlayState is the TUI overlay/focus stack. Only the top overlay is drawn;
// closing it restores the overlay below and then the transcript.
type overlayState struct {
	kind   OverlayKind
	stack  []overlayFrame
	focus  int
	help   []string
	title  string
	scroll int

	table    *tableOverlay
	file     *fileOverlay
	model    *modelOverlay
	effort   *effortOverlay
	session  *sessionOverlay
	image    *imageOverlay
	agents   *agentsOverlay
	settings *settingsOverlay
}

// overlayFrame is the top overlay's scrollable text state, saved when another
// overlay opens above it. Restoring it keeps a stacked Help, Details, prompt,
// or request panel's own body and title instead of the overlay above's.
type overlayFrame struct {
	kind   OverlayKind
	help   []string
	title  string
	scroll int
}

func (o *overlayState) push(kind OverlayKind) {
	if o.kind != OverlayNone {
		o.stack = append(o.stack, overlayFrame{kind: o.kind, help: o.help, title: o.title, scroll: o.scroll})
		if len(o.stack) > maxOverlayStack {
			o.stack = o.stack[len(o.stack)-maxOverlayStack:]
		}
	}
	o.kind = kind
	o.focus = 0
	o.scroll = 0
}

func (o *overlayState) pop() {
	o.kind = OverlayNone
	if n := len(o.stack); n > 0 {
		frame := o.stack[n-1]
		o.stack = o.stack[:n-1]
		o.kind, o.help, o.title, o.scroll = frame.kind, frame.help, frame.title, frame.scroll
	}
	o.focus = 0
}

func (m *App) closeOverlay() {
	if m.overlay.kind == OverlayModel {
		m.cancelModelRefresh()
	}
	m.overlay.pop()
	m.layout()
}

func (m *App) closeOverlayCmd() tea.Cmd {
	cmd := m.clearImageViewerCmd()
	m.closeOverlay()
	return cmd
}

// insert routes text to the focused overlay filter. It reports whether the
// overlay consumed the text.
func (o *overlayState) insert(m *App, text string) bool {
	switch o.kind {
	case OverlayFile:
		if o.file != nil {
			o.file.insertFilter(text)
			return true
		}
	case OverlayModel:
		if o.model != nil {
			o.model.insertFilter(text)
			return true
		}
	case OverlayEffort:
		if o.effort != nil {
			o.effort.insertFilter(text)
			return true
		}
	case OverlaySession:
		if o.session != nil {
			o.session.insertFilter(text)
			return true
		}
	case OverlayAgents:
		if o.agents != nil {
			if o.agents.insert(text) {
				return true
			}
			return o.agents.command(text)
		}
	case OverlaySettings:
		if o.settings != nil {
			if o.settings.insert(text) {
				return true
			}
			return o.settings.command(m, text)
		}
	}
	return false
}

// cancelEdit lets an overlay's inline editor consume Esc instead of closing
// the overlay. It reports whether it handled the key.
func (o *overlayState) cancelEdit() bool {
	if o.kind == OverlayAgents && o.agents != nil && o.agents.editing {
		o.agents.cancelEdit()
		return true
	}
	if o.kind == OverlaySettings && o.settings != nil && o.settings.editing {
		o.settings.cancelEdit()
		return true
	}
	return false
}

func (o *overlayState) resize(m *App, width, height int) {
	_ = o.resizeCmd(m, width, height)
}

func (o *overlayState) resizeCmd(m *App, width, height int) tea.Cmd {
	innerW, innerH := boxInner(width, height)
	if o.file != nil {
		o.file.resize(innerW, innerH)
	}
	if o.model != nil {
		o.model.resize(innerW, innerH)
	}
	if o.effort != nil {
		o.effort.resize(innerW, innerH)
	}
	if o.session != nil {
		o.session.resize(innerW, innerH)
	}
	if o.agents != nil {
		o.agents.resize(innerW, innerH)
	}
	if o.settings != nil {
		o.settings.resize(innerW, innerH)
	}
	if o.table != nil {
		o.table.resize(innerW, innerH)
	}
	if o.image != nil {
		return o.image.resize(m, innerW, innerH)
	}
	return nil
}

// wheel scrolls the top overlay by one wheel notch. Overlays without a vertical
// list or scroll area ignore it, so the wheel never leaks into the transcript
// while a modal is open.
func (o *overlayState) wheel(up bool) {
	switch o.kind {
	case OverlayHelp, OverlayDetails, OverlayPrompt, OverlayRequest:
		if up {
			o.scroll = max(0, o.scroll-mouseWheelLines)
		} else {
			o.scroll += mouseWheelLines
		}
	case OverlayTable:
		if o.table != nil {
			o.table.wheel(up)
		}
	case OverlayFile:
		if o.file != nil {
			o.file.wheel(up)
		}
	case OverlayModel:
		if o.model != nil {
			o.model.wheel(up)
		}
	case OverlayEffort:
		if o.effort != nil {
			o.effort.wheel(up)
		}
	case OverlaySession:
		if o.session != nil {
			o.session.wheel(up)
		}
	case OverlayAgentHub:
		if up {
			o.scroll = max(0, o.scroll-1)
		} else {
			o.scroll++
		}
	case OverlayAgents:
		if o.agents != nil {
			o.agents.wheel(up)
		}
	case OverlaySettings:
		if o.settings != nil {
			o.settings.wheel(up)
		}
	}
}

func (o *overlayState) update(m *App, msg tea.KeyPressMsg) tea.Cmd {
	key := msg.Keystroke()
	switch key {
	case "tab", "shift+tab":
		o.focus = 1 - o.focus
		return nil
	}
	switch o.kind {
	case OverlayHelp, OverlayDetails, OverlayPrompt, OverlayRequest, OverlayAgentHub:
		switch key {
		case "up", "k":
			o.scroll = max(0, o.scroll-1)
		case "down", "j":
			o.scroll++
		case "pgup":
			o.scroll = max(0, o.scroll-8)
		case "pgdown":
			o.scroll += 8
		}
		if o.kind == OverlayAgentHub {
			o.scroll = min(o.scroll, max(0, len(m.children)-1))
			if key == "enter" {
				return m.focusAgentHubRow()
			}
		}
		return nil
	case OverlayTable:
		if o.table != nil {
			return o.table.update(msg)
		}
	case OverlayFile:
		if o.file != nil {
			return o.file.update(m, msg)
		}
	case OverlayModel:
		if o.model != nil {
			return o.model.update(m, msg)
		}
	case OverlayEffort:
		if o.effort != nil {
			return o.effort.update(m, msg)
		}
	case OverlaySession:
		if o.session != nil {
			return o.session.update(m, msg)
		}
	case OverlayAgents:
		if o.agents != nil {
			return o.agents.update(msg)
		}
	case OverlaySettings:
		if o.settings != nil {
			return o.settings.update(m, msg)
		}
	case OverlayImage:
		if o.image != nil {
			return o.image.update(m, msg)
		}
	}
	return nil
}

func (o *overlayState) view(m *App) string {
	t := m.uiTheme()
	innerW, innerH := boxInner(m.width, m.height)
	var title string
	var content string
	switch o.kind {
	case OverlayHelp:
		title = "help"
		content = renderScroll(o.help, innerW, innerH, o.scroll)
	case OverlayPrompt, OverlayRequest:
		title = o.title
		// The title row is part of the box, so the scroll area is one row
		// shorter; otherwise a full-height body pushes the title out.
		content = renderScrollWrapped(o.help, innerW, max(1, innerH-1), o.scroll)
	case OverlayDetails:
		title = "details"
		content = renderScroll(o.help, innerW, innerH, o.scroll)
	case OverlayTable:
		title = "table · Ctrl-T"
		if o.table != nil {
			content = o.table.view(innerW, innerH)
			if o.focus == 1 {
				title += " · actions"
			}
		}
	case OverlayFile:
		title = "file picker · Ctrl-O"
		if o.file != nil {
			content = o.file.view()
		}
	case OverlayModel:
		title = "model picker · Ctrl-P"
		if o.model != nil {
			content = o.model.view()
		}
	case OverlayEffort:
		title = "thinking effort · F2"
		if o.effort != nil {
			content = o.effort.view()
		}
	case OverlaySession:
		title = "resume session"
		if o.session != nil {
			content = o.session.view()
		}
	case OverlayAgentHub:
		title = "agent hub · live roster"
		content = m.agentHubView(innerW, innerH)
	case OverlayAgents:
		title = "agents · definitions · read-only"
		if o.agents != nil {
			content = o.agents.view()
		}
	case OverlaySettings:
		title = "settings · config file"
		if o.settings != nil {
			content = o.settings.viewText(m)
		}
	case OverlayImage:
		title = "image · Ctrl-G"
		if o.image != nil {
			content = o.image.view()
		}
	}
	body := t.label.Render(title) + "\n" + content
	return t.box.Render(fitLines(body, innerW, innerH))
}

func boxInner(width, height int) (int, int) {
	boxW := min(width-2, max(38, width*9/10))
	boxH := min(height-2, max(8, height*4/5))
	return max(10, boxW-4), max(3, boxH-2)
}

// wheelList moves a Bubbles list cursor by one wheel notch. The list has no
// separate scroll position, so the cursor is the scroll; moving it past a page
// boundary turns the page, and the clamps at each end come from CursorUp and
// CursorDown themselves.
func wheelList(l *list.Model, up bool) {
	for range mouseWheelLines {
		if up {
			l.CursorUp()
			continue
		}
		l.CursorDown()
	}
}

// themeList applies the active palette to one picker list. Bubbles' defaults
// hardcode dark colors, so a background-painting theme sets the delegate,
// filter input, and title styles explicitly; the built-in theme keeps the
// Bubbles defaults.
func (m *App) themeList(l *list.Model) {
	t := m.uiTheme()
	delegate := list.NewDefaultDelegate()
	input := textinput.DefaultDarkStyles()
	listStyles := list.DefaultStyles(true)
	if t.paintsFrame() {
		text := lipgloss.NewStyle().Foreground(t.textColor)
		dim := lipgloss.NewStyle().Foreground(t.mutedColor)
		delegate.Styles.NormalTitle = delegate.Styles.NormalTitle.Foreground(t.textColor)
		delegate.Styles.NormalDesc = delegate.Styles.NormalDesc.Foreground(t.mutedColor)
		delegate.Styles.SelectedTitle = delegate.Styles.SelectedTitle.
			BorderForeground(t.accentColor).Foreground(t.accentColor)
		delegate.Styles.SelectedDesc = delegate.Styles.SelectedTitle
		delegate.Styles.DimmedTitle = delegate.Styles.DimmedTitle.Foreground(t.mutedColor)
		delegate.Styles.DimmedDesc = delegate.Styles.DimmedDesc.Foreground(t.mutedColor)
		listStyles = list.DefaultStyles(!t.light)
		listStyles.Title = listStyles.Title.Background(t.accentColor).Foreground(t.background)
		listStyles.StatusBar = listStyles.StatusBar.Foreground(t.mutedColor)
		listStyles.StatusBarActiveFilter = listStyles.StatusBarActiveFilter.Foreground(t.textColor)
		listStyles.StatusBarFilterCount = listStyles.StatusBarFilterCount.Foreground(t.mutedColor)
		listStyles.StatusEmpty = listStyles.StatusEmpty.Foreground(t.mutedColor)
		listStyles.NoItems = listStyles.NoItems.Foreground(t.mutedColor)
		listStyles.Spinner = listStyles.Spinner.Foreground(t.mutedColor)
		input = textinput.DefaultStyles(!t.light)
		input.Focused.Text = text
		input.Blurred.Text = dim
		input.Focused.Prompt = dim
		input.Blurred.Prompt = dim
		input.Cursor.Color = t.accentColor
	}
	l.Styles = listStyles
	l.FilterInput.SetStyles(input)
	l.SetDelegate(delegate)
}

// refreshThemedOverlays reapplies the active palette to overlays that captured
// a style when they opened. The help and details bodies are pre-rendered, so
// they are rebuilt; the pickers and table update their style sets in place.
func (m *App) refreshThemedOverlays() {
	t := m.uiTheme()
	rebuild := func(kind OverlayKind, lines []string) []string {
		switch kind {
		case OverlayHelp:
			return m.helpOverlayLines(t)
		case OverlayDetails:
			return m.detailsOverlayLines(t)
		default:
			return lines
		}
	}
	for i := range m.overlay.stack {
		frame := &m.overlay.stack[i]
		frame.help = rebuild(frame.kind, frame.help)
	}
	m.overlay.help = rebuild(m.overlay.kind, m.overlay.help)
	if file := m.overlay.file; file != nil {
		m.themeList(&file.list)
	}
	if model := m.overlay.model; model != nil {
		m.themeList(&model.list)
	}
	if effort := m.overlay.effort; effort != nil {
		m.themeList(&effort.list)
	}
	if session := m.overlay.session; session != nil {
		m.themeList(&session.list)
	}
	if overlay := m.overlay.table; overlay != nil {
		overlay.table.SetStyles(table.Styles{
			Header:   t.label,
			Cell:     lipgloss.NewStyle().Padding(0, 1),
			Selected: lipgloss.NewStyle().Reverse(true),
		})
	}
}

func renderScroll(lines []string, width, height, offset int) string {
	if len(lines) == 0 {
		return ""
	}
	offset = min(offset, max(0, len(lines)-1))
	end := min(len(lines), offset+height)
	return fitLines(strings.Join(lines[offset:end], "\n"), width, height)
}

// renderScrollWrapped is the wrap-aware scroll path for the prompt and request
// views. They exist to show their content, so a long line is wrapped instead of
// truncated. The offset counts rendered rows, which keeps scrolling stable when
// a resize changes the wrap.
func renderScrollWrapped(lines []string, width, height, offset int) string {
	wrapped := wrapOverlayLines(lines, width)
	if len(wrapped) == 0 {
		return ""
	}
	offset = clampInt(offset, 0, max(0, len(wrapped)-height))
	end := min(len(wrapped), offset+height)
	return strings.Join(wrapped[offset:end], "\n")
}

// wrapOverlayLines hard-wraps each logical line at width cells. Leading spaces
// are preserved so JSON indentation and section alignment survive.
func wrapOverlayLines(lines []string, width int) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if line == "" {
			out = append(out, "")
			continue
		}
		out = append(out, strings.Split(ansi.Hardwrap(line, width, true), "\n")...)
	}
	return out
}
