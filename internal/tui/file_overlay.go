package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"

	"github.com/eddiectc/aharness/tools"
)

// maxFilePickerEntries bounds one directory listing in the file picker. The
// picker does not recurse, so this is the whole read for a directory.
const maxFilePickerEntries = 2_000

// fileOverlay is a Bubbles list constrained to the workspace root. Bubbles'
// filepicker reads directories directly and cannot enforce os.Root/symlink
// containment, so the picker keeps Bubbles' list/filter UX but reads entries
// only through tools.Workspace.ListDisplayDir.
type fileOverlay struct {
	root   *tools.Workspace
	dir    string
	list   list.Model
	err    string
	width  int
	height int
}

type fileItem struct {
	name string
	rel  string
	dir  bool
}

func (f fileItem) Title() string {
	if f.dir {
		return f.name + "/"
	}
	return f.name
}

func (f fileItem) Description() string { return f.rel }

func (f fileItem) FilterValue() string { return f.name }

func (m *App) openFileOverlay() tea.Cmd {
	root := m.isWorkspace()
	if root == nil {
		m.notice = "file picker requires a workspace"
		return nil
	}
	fo := &fileOverlay{root: root, dir: "."}
	fo.reload("")
	if fo.err != "" {
		m.notice = fo.err
		return nil
	}
	m.themeList(&fo.list)
	m.overlay.file = fo
	m.overlay.push(OverlayFile)
	m.overlay.resize(m, m.width, m.height)
	return nil
}

func (f *fileOverlay) reload(dir string) {
	entries, err := f.root.ListDisplayDir(dir, maxFilePickerEntries)
	if err != nil {
		f.err = SanitizeLine(err.Error())
		return
	}
	f.err = ""
	f.dir = dir
	if f.dir == "" {
		f.dir = "."
	}
	items := make([]list.Item, 0, len(entries)+1)
	if f.dir != "." {
		parent := filepath.Dir(f.dir)
		items = append(items, fileItem{name: "..", rel: parent})
	}
	for _, entry := range entries {
		if hasControlRune(entry.Name) {
			f.err = "some file names were rejected because they contain control characters"
			continue
		}
		items = append(items, fileItem{name: SanitizeLine(entry.Name), rel: entry.Rel, dir: entry.Dir})
	}
	if f.list.Width() == 0 {
		f.list = list.New(items, list.NewDefaultDelegate(), f.width, f.height)
		f.list.SetFilteringEnabled(true)
		f.list.SetShowFilter(true)
		f.list.SetShowStatusBar(true)
		f.list.SetShowHelp(false)
		f.list.SetShowPagination(false)
		f.list.SetStatusBarItemName("file", "files")
	} else {
		f.list.SetFilterText("")
		f.list.SetItems(items)
	}
	f.list.Title = "files: ./" + strings.TrimPrefix(SanitizeLine(f.dir), "./")
	f.list.SetFilterText("")
}

func hasControlRune(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return true
		}
	}
	return false
}

func (f *fileOverlay) insertFilter(text string) {
	f.list.SetFilterText(f.list.FilterInput.Value() + text)
}

func (f *fileOverlay) resize(width, height int) {
	f.width, f.height = width, height
	f.list.SetSize(width, max(3, height-2))
}

func (f *fileOverlay) view() string {
	if f.err != "" {
		return SanitizeLine(f.err)
	}
	return f.list.View()
}

func (f *fileOverlay) wheel(up bool) { wheelList(&f.list, up) }

func (f *fileOverlay) update(m *App, msg tea.KeyPressMsg) tea.Cmd {
	key := msg.Keystroke()
	if key == "enter" || key == "right" || key == "l" {
		item, ok := f.list.SelectedItem().(fileItem)
		if !ok {
			return nil
		}
		if item.dir {
			f.reload(item.rel)
			return nil
		}
		if item.rel == "" {
			return nil
		}
		if err := f.confirm(item.rel); err != nil {
			m.notice = SanitizeLine(err.Error())
			return nil
		}
		m.closeOverlay()
		m.composer.InsertString(item.rel)
		m.layout()
		return nil
	}
	if (key == "left" || key == "backspace" || key == "h") && f.list.FilterInput.Value() == "" {
		if f.dir != "." {
			f.reload(filepath.Dir(f.dir))
		}
		return nil
	}
	updated, cmd := f.list.Update(msg)
	f.list = updated
	return cmd
}

// confirm rechecks containment and regular-file status without reading the file.
func (f *fileOverlay) confirm(rel string) error {
	dir := filepath.Dir(rel)
	entries, err := f.root.ListDisplayDir(dir, maxFilePickerEntries)
	if err != nil {
		return err
	}
	name := filepath.Base(rel)
	for _, entry := range entries {
		if entry.Name == name && !entry.Dir {
			return nil
		}
	}
	return fmt.Errorf("%s is not a selectable workspace file", rel)
}
