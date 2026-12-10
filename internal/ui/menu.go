package ui

import "strings"

type MenuState struct{ Column, Row, Top int }
type menuItem struct {
	Label, Shortcut string
	Run             func()
}
type menuSection struct {
	Name  string
	X     int
	Items []menuItem
}

func (a *App) menuSections() []menuSection {
	function := func(n int) func() { return func() { a.function(n) } }
	context := a.Panels[a.Active].actionContext()
	single := func(label, shortcut string, run func()) menuItem {
		return context.item(panelSingleItemAction, label, shortcut, run)
	}
	fileView := func(label, shortcut string, run func()) menuItem {
		return context.item(panelFileViewAction, label, shortcut, run)
	}
	fileList := func(label, shortcut string, run func()) menuItem {
		return context.item(panelListAction, label, shortcut, run)
	}
	panel := func(index int) []menuItem {
		items := []menuItem{}
		for _, view := range []string{"Brief", "Medium", "Full", "Wide", "Detailed", "", "Info panel", "Tree panel", "Quick view"} {
			if view == "" {
				items = append(items, menuItem{})
				continue
			}
			view := view
			label := panelViewLabel(view)
			if a.Panels[index].View == view || (a.Panels[index].View == "" && view == "Full") {
				label = "✓ " + label
			}
			items = append(items, menuItem{label, "", func() { a.setView(index, view) }})
		}
		items = append(items, []menuItem{
			{},
			{"Sort modes…", "⌃F12", func() { a.sortMenu(index) }},
			{"Panel on/off", []string{"⌘F1", "⌘F2"}[index], func() { a.togglePanel(index) }},
			{"Re-read", "⌘R", func() { a.rereadPanel(index) }},
			{"Change volume…", []string{"⌥F1", "⌥F2"}[index], func() { a.volumes(index) }},
		}...)
		return append(items, a.connectionMenuItems(index)...)
	}
	settings := func(kind string) func() { return func() { a.settingsMenu(kind) } }
	sections := []menuSection{
		{"Left", 2, panel(0)},
		{"Files", 11, []menuItem{
			single("Open with macOS", "⇧Enter", a.openSystemSelected),
			context.item(panelViewItemAction, "View / folder size", "F3", function(3)), {"Calculate all folder sizes", "⌘⌥F3", func() { a.calculateFolderSizes(true) }}, single("Edit", "F4", function(4)),
			single("Alternate viewer", "⌥F3", func() { a.openConfigured(false, true, false) }), single("Alternate editor", "⌥F4", func() { a.openConfigured(true, true, false) }),
			single("Internal viewer", "⌘⇧F3", func() { a.openConfigured(false, false, true) }), single("Internal editor", "⌘⇧F4", func() { a.openConfigured(true, false, true) }),
			{"New file…", "⇧F4", a.newFile},
			context.item(panelCopyAction, "Copy…", "F5", function(5)), context.item(panelMoveAction, "Rename or move…", "F6", function(6)), single("Link…", "⌥F6", a.createLink),
			{"Make folder…", "F7", function(7)}, context.item(panelDeleteAction, "Move to Trash…", "F8", function(8)),
			context.item(panelDeleteAction, "Delete permanently…", "⇧F8", func() { a.deleteSelected(true) }),
			{"Create archive…", "⇧F1", a.archiveCreate}, single("Extract archive…", "⇧F2", a.archiveExtract), single("Archive commands…", "⇧F3", a.archiveCommands),
			{"File attributes…", "", a.fileAttributes}, {"Apply command…", "", a.applyCommand}, {"Describe files…", "", a.describeFiles},
			{"Select group…", "Num +", func() { a.selectGroup("Select") }}, {"Deselect group…", "Num −", func() { a.selectGroup("Deselect") }},
			{"Invert selection", "Num *", func() { a.selectGroup("Invert") }}, {"Restore selection", "⌘M", func() { a.selectGroup("Restore") }},
		}},
		{"Commands", 21, []menuItem{
			{"Network connections…", "", a.networkMenu},
			fileView("Quick view on/off", "⌃Q", func() { a.toggleOtherView("Quick view") }),
			fileView("Quick Live Metrics", "⌃⇧Q", a.toggleQuickMetrics),
			{"New window", "⌘N", func() { a.NewWindow = true }},
			fileList("Find file…", "⌥F7", func() { a.findFiles(false) }), {"Command history", "⌥F8", func() { a.historyMenu("Commands") }},
			fileList("Find folder…", "", func() { a.findFiles(true) }), fileList("Folder tree", "⌥F10", a.treeMenu),
			{"File view/edit history", "⌥F11", func() { a.historyMenu("Files") }}, {"Folder history", "⌥F12", func() { a.historyMenu("Folders") }},
			fileList("Same location in other panel", "⌘=", a.matchOtherPanel),
			{"Swap panels", "⌘U", func() { a.Panels[0], a.Panels[1] = a.Panels[1], a.Panels[0]; a.previewKey = "" }},
			{"Panels on/off / terminal", "⌘O", a.showTerminal},
			fileList("Compare folders", "", a.compareFolders), single("User menu", "F2", a.userMenu), {"Edit user menu…", "", a.editUserMenu},
			{"File associations…", "", a.fileAssociations}, {"Bookmarks…", "⌘⌥0…9", a.bookmarksMenu}, {"Edit sort groups…", "", settings("Sort groups")},
			fileList("File panel filter…", "", func() { a.filterPanel(a.Active) }), {"Screens list", "F12", a.screenMenu}, {"Last messages…", "", a.showMessages},
			{"Full screen", "⌃⌘F", func() { a.Fullscreen = true }}, {"Task list", "", a.taskList}, {"Mounted volumes", "", func() { a.volumes(a.Active) }},
			single("Insert filename", "⌘Enter", a.insertFilename), {"Quit", "⌘Q", a.RequestQuit},
		}},
		{"Options", 34, []menuItem{
			{"General settings…", "", settings("General settings")},
			{"Panel settings…", "", settings("Panel settings")},
			{"Terminal settings…", "", settings("Terminal settings")},
			{"AI Spaces…", "", a.aiSettings},
			{},
			{"Viewer settings…", "", settings("Viewer settings")},
			{"Editor settings…", "", settings("Editor settings")},
			{"Advanced…", "", settings("Advanced settings")},
			{},
			{"Full Disk Access…", "", func() {
				a.DiskAccessSettings = true
				a.Status = "Enable this copy of FarshMac in Full Disk Access (+ or drag from Finder), then quit and reopen."
			}},
			{},
			{"Save setup", "⇧F9", func() { a.saveSetup() }}, {"Keyboard reference", "F1", function(1)},
		}},
		{"Right", 46, panel(1)},
	}
	if name, items := a.auxiliaryMenu(); items != nil {
		sections[1].Name, sections[1].Items = name, items
	} else if extra := a.Panels[a.Active].backend().MenuSection(a, &a.Panels[a.Active]); extra != nil {
		extra.X = 46
		sections = append(sections[:4], *extra, sections[4])
		sections[5].X = 46 + len([]rune(extra.Name)) + 2
	}
	return sections
}

func (a *App) menuKey(m Message) {
	menu := a.Menu
	sections := a.menuSections()
	section := sections[menu.Column]
	items := section.Items
	switch m.Key {
	case "Escape", "F9":
		a.Menu = nil
	case "9":
		if m.Meta {
			a.Menu = nil
		}
	case "ArrowLeft":
		menu.Column = (menu.Column + len(sections) - 1) % len(sections)
		menu.Row = 0
	case "ArrowRight":
		menu.Column = (menu.Column + 1) % len(sections)
		menu.Row = 0
	case "Tab":
		switch menu.Column {
		case 0:
			menu.Column = len(sections) - 1
		case len(sections) - 1:
			menu.Column = 0
		default:
			menu.Column = len(sections) - 1
			if a.Active == 1 {
				menu.Column = 0
			}
		}
		menu.Row = 0
	case "ArrowDown":
		if a.Settings.MenuWrap {
			menu.Row = (menu.Row + 1) % len(items)
		} else {
			menu.Row = min(menu.Row+1, len(items)-1)
		}
	case "ArrowUp":
		if a.Settings.MenuWrap {
			menu.Row = (menu.Row + len(items) - 1) % len(items)
		} else {
			menu.Row = max(menu.Row-1, 0)
		}
	case "Home":
		menu.Row = 0
	case "End":
		menu.Row = len(items) - 1
	case "PageDown":
		menu.Row = min(len(items)-1, menu.Row+a.Rows-5)
	case "PageUp":
		menu.Row = max(0, menu.Row-a.Rows+5)
	case "Enter":
		if a.menuItemDisabled(section, items[menu.Row]) {
			return
		}
		a.lastMenu = *menu
		run := items[menu.Row].Run
		a.Menu = nil
		if run != nil {
			run()
		}
	}
	if a.Menu != nil {
		items = a.menuSections()[menu.Column].Items
		direction := 1
		if m.Key == "ArrowUp" || m.Key == "PageUp" || m.Key == "End" {
			direction = -1
		}
		for items[menu.Row].Run == nil {
			menu.Row = (menu.Row + direction + len(items)) % len(items)
		}
	}
}

func (a *App) menuBounds() (x, y, w, h int) {
	section := a.menuSections()[a.Menu.Column]
	w = min(44, a.Cols-2)
	h = min(len(section.Items)+2, a.Rows-3)
	a.Menu.Top = max(0, min(a.Menu.Top, len(section.Items)-(h-2)))
	if a.Menu.Row < a.Menu.Top {
		a.Menu.Top = a.Menu.Row
	}
	if a.Menu.Row >= a.Menu.Top+h-2 {
		a.Menu.Top = a.Menu.Row - h + 3
	}
	return min(section.X, a.Cols-w), 1, w, h
}
func (a *App) menuClick(m Message) {
	x, y, w, h := a.menuBounds()
	if m.X > x && m.X < x+w-1 && m.Y > y && m.Y < y+h-1 {
		section := a.menuSections()[a.Menu.Column]
		items := section.Items
		index := a.Menu.Top + m.Y - y - 1
		if index < 0 || index >= len(items) {
			return
		}
		item := items[index]
		if item.Run == nil || a.menuItemDisabled(section, item) {
			return
		}
		a.Menu = nil
		item.Run()
		return
	}
	a.Menu = nil
}
func (a *App) drawMenu(g *Grid) {
	sections := a.menuSections()
	section := sections[a.Menu.Column]
	g.Text(section.X, 0, section.Name, White, Black, len(section.Name))
	x, y, w, h := a.menuBounds()
	g.Occlusions = append(g.Occlusions, modalRect{x, y, w, h}, modalRect{x + 1, y + 1, w, h})
	g.Fill(x+1, y+1, w, h, Black, Black)
	g.Box(x, y, w, h, White, Cyan)
	for row := 0; row < h-2; row++ {
		i := a.Menu.Top + row
		if i >= len(section.Items) {
			break
		}
		item := section.Items[i]
		if item.Label == "" {
			g.Text(x+1, y+1+row, strings.Repeat("─", w-2), White, Cyan, w-2)
			g.Set(x, y+1+row, "╟", White, Cyan)
			g.Set(x+w-1, y+1+row, "╢", White, Cyan)
			continue
		}
		fg, bg := uint32(White), uint32(Cyan)
		shortcut := uint32(Yellow)
		if a.menuItemDisabled(section, item) {
			fg = Gray
			shortcut = Gray
		}
		if i == a.Menu.Row {
			bg = Black
		}
		g.Fill(x+1, y+1+row, w-2, 1, fg, bg)
		label := strings.TrimPrefix(item.Label, "✓ ")
		if label != item.Label {
			g.Set(x+1, y+1+row, "✓", fg, bg)
		}
		g.Text(x+2, y+1+row, label, fg, bg, w-4-len([]rune(item.Shortcut)))
		g.Text(x+w-11, y+1+row, item.Shortcut, shortcut, bg, 9)
	}
}

// menuItemDisabled also checks capabilities that depend on the backend.
func (a *App) menuItemDisabled(section menuSection, item menuItem) bool {
	if item.Run == nil {
		return true
	}
	label := strings.TrimPrefix(item.Label, "✓ ")
	switch section.Name {
	case "Left", "Right":
		p := a.Panels[0]
		if section.Name == "Right" {
			p = a.Panels[1]
		}
		switch label {
		case "Info panel", "Quick view":
			// Turning a server or cluster panel itself into a view loses its
			// listing; Ctrl+Q previews it from the other panel instead.
			return !p.can(capInfo)
		case "Tree panel":
			return !p.can(capTree)
		case "Sort modes…":
			return p.filePanelHidden()
		}
		return false
	}
	p := a.Panels[a.Active]
	other := a.Panels[1-a.Active]
	switch label {
	case "Open with macOS":
		return !p.can(capSystemOpen)
	case "Archive commands…":
		return !p.can(capArchiveOps)
	case "Find file…", "Find folder…":
		return !p.can(capFind)
	case "Folder tree":
		return !p.can(capTree)
	case "User menu":
		return !p.can(capUserMenu)
	case "Edit":
		return !p.can(capEdit)
	case "Rename or move…":
		return !p.can(capRename)
	case "Make folder…":
		return !p.can(capMkdir)
	case "Move to Trash…", "Delete permanently…":
		return !p.can(capDelete)
	case "New file…":
		return !p.can(capNewFile)
	case "Link…":
		return !p.can(capLinks)
	case "File attributes…", "Describe files…":
		return !p.can(capAttributes)
	case "Apply command…":
		return !p.can(capUserMenu)
	case "Create archive…":
		return !p.can(capArchiveOps) || p.virtual(p.Path) || !other.can(capLocalOutput)
	case "Extract archive…":
		return !p.can(capArchiveOps) || !other.can(capLocalOutput)
	}
	return false
}
