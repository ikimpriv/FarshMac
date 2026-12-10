package ui

type panelAction uint8

const (
	panelListAction panelAction = iota
	panelFileViewAction
	panelCopyAction
	panelMoveAction
	panelSingleItemAction
	panelViewItemAction
	panelRenameAction
	panelDeleteAction
)

type panelActionContext struct {
	panel       *Panel
	first       int
	count       int
	foldersOnly bool
}

func (p *Panel) actionContext() panelActionContext {
	first, count, foldersOnly := p.markedSelection()
	return panelActionContext{p, first, count, foldersOnly}
}

func (c panelActionContext) allows(action panelAction) bool {
	if c.panel.filePanelHidden() {
		return false
	}
	if action == panelFileViewAction {
		return !c.panel.auxiliaryView()
	}
	if action == panelCopyAction || action == panelMoveAction || action == panelRenameAction {
		if c.panel.Docker != nil && !c.panel.can(capCopyIn) {
			return false
		}
		if c.panel.AI != nil {
			agents, _ := c.panel.aiSelection()
			if len(agents) != 0 {
				return false
			}
		}
	}
	if c.count <= 1 {
		return true
	}
	switch action {
	case panelSingleItemAction:
		return false
	case panelViewItemAction:
		return c.foldersOnly && c.panel.can(capFolderSize)
	case panelRenameAction:
		return c.panel.kind() == backendLocal || c.panel.endpoint().Opener != nil
	case panelDeleteAction:
		if c.panel.AI != nil {
			agents, files := c.panel.aiSelection()
			return len(agents) == 0 || len(files) == 0
		}
		return c.panel.Kube == nil || c.panel.kubeLevel().Level != kubeRoot
	}
	return true
}

func (c panelActionContext) item(action panelAction, label, shortcut string, run func()) menuItem {
	if !c.allows(action) {
		run = nil
	}
	return menuItem{label, shortcut, run}
}

// markedSelection distinguishes zero, one and multiple visible marks, and
// whether a group contains only folders.
func (p *Panel) markedSelection() (first, count int, foldersOnly bool) {
	first, foldersOnly = -1, true
	if len(p.Marked) == 0 {
		return
	}
	for i, entry := range p.Entries {
		if entry.Name != ".." && p.Marked[entry.Name] {
			if first < 0 {
				first = i
			}
			count++
			foldersOnly = foldersOnly && entry.Dir
			if count == len(p.Marked) || count > 1 && !foldersOnly {
				break
			}
		}
	}
	return
}

func (a *App) requireSingleItem(p *Panel) bool {
	return a.requirePanelAction(p, panelSingleItemAction)
}

func (a *App) requirePanelAction(p *Panel, action panelAction) bool {
	c := p.actionContext()
	if !c.allows(action) {
		a.Status = "This command requires a single item"
		if p.filePanelHidden() {
			a.Status = "Switch to a file panel first (Tab)"
		} else if action == panelCopyAction || action == panelMoveAction || action == panelRenameAction && p.AI != nil && p.can(capCopyIn) {
			a.Status = "This selection cannot be copied or moved"
		} else if action == panelDeleteAction && p.AI != nil {
			a.Status = "Select agents or files separately"
		}
		return false
	}
	if c.count == 1 && (action == panelSingleItemAction || action == panelViewItemAction || action == panelRenameAction || action == panelDeleteAction) {
		p.Cursor = c.first
	}
	return true
}

func (a *App) panelKeys() [10]string {
	p := &a.Panels[a.Active]
	if p.filePanelHidden() {
		switch a.mods {
		case 0:
			keys := [10]string{0: "Help", 8: "Menu"}
			if p.View == "Info panel" && a.infoDescriptionPaths[a.Active] != "" {
				keys[2], keys[3] = "View", "Edit"
			}
			return keys
		case modShift:
			return [10]string{8: "Save"}
		case modAlt:
			return [10]string{0: "Left", 1: "Right", 7: "Histry"}
		default:
			return [10]string{}
		}
	}
	keys := p.backend().KeyBar(p, a.mods)
	context := p.actionContext()
	hide := func(action panelAction, indexes ...int) {
		if !context.allows(action) {
			for _, i := range indexes {
				keys[i] = ""
			}
		}
	}
	switch a.mods {
	case 0:
		hide(panelSingleItemAction, 1, 3)
		hide(panelViewItemAction, 2)
		hide(panelCopyAction, 4)
		hide(panelMoveAction, 5)
		hide(panelDeleteAction, 7)
	case modShift:
		hide(panelSingleItemAction, 1, 2, 4)
		hide(panelRenameAction, 5)
		hide(panelDeleteAction, 7)
		if p.Kube != nil && p.kubeLevel().Level != kubeContainerFS {
			hide(panelSingleItemAction, 3)
		}
	case modAlt:
		hide(panelSingleItemAction, 2, 3, 5)
	}
	return keys
}
