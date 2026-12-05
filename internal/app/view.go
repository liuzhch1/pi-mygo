package app

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/liuzhch1/pi-mygo/internal/pi"
)

const (
	contentMaxWidth = 860

	sidebarMinWidth        float32 = 190
	sidebarMaxWidth        float32 = 440
	sidebarMinContentWidth float32 = 520
	sidebarAutoShowGap     float32 = 40
)

func (a *app) View(c *ui.Context) {
	p := applyTheme(c)
	a.updateMarkdownTheme(c)
	width, _ := c.Size()
	a.autoHideSidebar(width)
	if c.Shortcut(ui.Cmd, ui.KeyB) {
		a.toggleSidebar()
	}
	if c.Shortcut(ui.Cmd, ui.KeyN) && a.activeProject != "" {
		a.newChat(a.activeProject)
	}
	if (c.Shortcut(ui.Cmd, ui.KeyJ) || c.Shortcut(ui.Ctrl, ui.KeyBackquote)) && a.activeProject != "" {
		a.toggleTerminal()
	}
	if c.Shortcut(0, ui.KeyEscape) {
		switch chat := a.activeChat(); {
		case a.edit != nil && !a.edit.Saving:
			a.edit = nil
		case chat != nil && chat.Running:
			// Stopping keys off the same shortcut the composer hints at; the
			// queue waits for the next turn, then pi aborts.
			a.stop(chat)
		}
	}
	if !a.copiedMessageIDEmpty() && time.Since(a.copiedAt) > 1200*time.Millisecond {
		a.copiedMessageID = ""
	} else if a.copiedMessageID != "" {
		c.After(1200*time.Millisecond - time.Since(a.copiedAt))
	}
	root := ui.Row(c).Fill().Background(c.Theme().Background).AlignItems(ui.Stretch)
	root.Children(func() {
		if a.sidebarOpen {
			a.sidebarWidth = clampSidebarWidth(a.sidebarWidth)
			if a.activeProject != "" {
				ui.Split(c, &a.sidebarWidth, func() { a.sidebar(c, p) }, func() { a.content(c, p) }).SplitReset(278).Grow(1)
				a.sidebarWidth = clampSidebarWidth(a.sidebarWidth)
			} else {
				a.sidebar(c, p)
				a.content(c, p)
			}
		} else {
			a.content(c, p)
		}
	})
	if a.addOpen {
		a.addProjectDialog(c)
	}
	if a.imagePreview != nil && a.imagePreview.open {
		a.imagePreviewDialog(c, width)
	}
}

func clampSidebarWidth(width float32) float32 {
	return min(max(width, sidebarMinWidth), sidebarMaxWidth)
}

func (a *app) toggleSidebar() {
	a.sidebarOpen = !a.sidebarOpen
	a.sidebarAutoHidden = false
}

func (a *app) autoHideSidebar(windowWidth float32) {
	hideBelow := a.sidebarWidth + sidebarMinContentWidth
	showAbove := hideBelow + sidebarAutoShowGap
	switch {
	case windowWidth < hideBelow:
		if !a.windowWasNarrow {
			if a.sidebarOpen {
				a.sidebarOpen = false
				a.sidebarAutoHidden = true
			}
			a.windowWasNarrow = true
		}
	case windowWidth >= showAbove:
		if a.windowWasNarrow {
			if a.sidebarAutoHidden {
				a.sidebarOpen = true
				a.sidebarAutoHidden = false
			}
			a.windowWasNarrow = false
		}
	}
}

func (a *app) copiedMessageIDEmpty() bool { return a.copiedMessageID == "" }

func (a *app) sidebar(c *ui.Context, p palette) {
	t := c.Theme()
	bar := c.TitleBar()
	width := a.sidebarWidth
	if a.activeProject == "" {
		width = 278
	}
	ui.Column(c).Width(width).FillHeight().Background(p.sidebar).BorderEndWidth(1).BorderColor(p.line).Children(func() {
		ui.Row(c).Height(maxFloat(bar.Height, 48)).Padding(0, 16, 0, maxFloat(bar.Left+16, 16)).AlignItems(ui.Center).DragWindow().Children(func() {
			ui.Text(c, "Pi").FontSize(14).Bold()
		})
		newButton := ui.ButtonBase(c).Label("New chat").Height(34).Margin(7, 10, 0, 10).Padding(0, 8).Radius(8).Justify(ui.Start).AlignItems(ui.Center).Gap(8)
		hoverBackground(c, newButton)
		newButton.Children(func() {
			icon(c, iconCompose, 15, t.TextMuted)
			ui.Text(c, "New chat").FontSize(13)
		})
		if newButton.Clicked() {
			if a.activeProject == "" {
				a.addOpen = true
			} else {
				a.newChat(a.activeProject)
			}
		}
		ui.Row(c).Height(34).Margin(12, 0, 0, 0).Padding(0, 18).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "PROJECTS").FontSize(11).Bold().TextColor(p.faint).Grow(1)
			add := glyphButton(c, iconPlus, "Add project", "Add project")
			if add.Clicked() {
				a.addOpen, a.addPath, a.addError = true, "", ""
			}
		})
		ui.Scroll(c).Grow(1).Padding(0, 10, 8, 10).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				for _, project := range a.projects {
					a.projectRow(c, project, p)
				}
				if a.booted && len(a.projects) == 0 {
					ui.Column(c).Gap(8).Padding(16, 10).Children(func() {
						ui.Text(c, "No projects").FontSize(13).Bold()
						ui.Text(c, "Add a folder to start a chat.").FontSize(12).TextColor(t.TextMuted)
						if ui.Button(c, "Add project").Clicked() {
							a.addOpen = true
						}
					})
				}
			})
		})

	})
}

func (a *app) projectRow(c *ui.Context, project Project, p palette) {
	t := c.Theme()
	expanded := a.expandedProjects[project.Path]
	selected := a.activeProject == project.Path && a.activeSession == ""
	row := ui.Row(c.Key("project-"+project.Path)).Height(32).Padding(0, 2, 0, 7).Gap(8).AlignItems(ui.Center).Radius(7).Label(project.Name + " project").Cursor(ui.CursorPointer)
	hovered := row.Hovered()
	if hovered || selected {
		row.Background(p.selected)
	}
	folder := iconFolder
	if expanded {
		folder = iconFolderOpen
	}
	row.Children(func() {
		icon(c, folder, 15, t.TextMuted)
		ui.Text(c, project.Name).FontSize(13).SingleLine().Grow(1).MinWidth(0)
		newChat := glyphButton(c, iconCompose, "New chat in "+project.Name, "New chat").IgnoreInput(!hovered)
		if !hovered {
			newChat.Opacity(0)
		}
		if newChat.Clicked() {
			a.newChat(project.Path)
		}
	})
	if row.Clicked() {
		a.expandedProjects[project.Path] = !expanded
		if a.activeSession == "" && a.activeProject != project.Path {
			a.newChat(project.Path)
		} else {
			a.persist()
		}
	}
	row.ContextMenu(func(m *ui.Menu) {
		if m.Item("New chat").Chosen() {
			a.newChat(project.Path)
		}
		if m.Item("Copy path").Chosen() {
			mygo.Clipboard.WriteText(project.Path)
		}
		m.Separator()
		if m.Item("Remove project").Chosen() {
			a.removeProject(project.Path)
		}
	})
	if !expanded {
		return
	}
	sessions := a.sessions[project.Path]
	visible := make([]pi.Session, 0, len(sessions))
	for _, session := range sessions {
		if !a.archivedSessions[session.Path] {
			visible = append(visible, session)
		}
	}
	count := len(visible)
	if !a.showAllSessions[project.Path] && count > visibleSessions {
		count = visibleSessions
	}
	for _, session := range visible[:count] {
		a.sessionRow(c, project.Path, session, p)
	}
	if count < len(visible) {
		moreLabel := "Show more"
		if a.showAllSessions[project.Path] {
			moreLabel = "Show less"
		}
		more := ui.ButtonBase(c).Label(moreLabel).Height(27).Padding(0, 27).Radius(6).AlignSelf(ui.Start)
		more.Children(func() {
			ui.Text(c, moreLabel).FontSize(12).TextColor(p.faint)
		})
		if more.Clicked() {
			a.showAllSessions[project.Path] = !a.showAllSessions[project.Path]
		}
	}
	if len(visible) == 0 {
		text := "No active chats"
		if len(sessions) > 0 {
			text = "All chats archived"
		}
		ui.Text(c, text).FontSize(12).TextColor(p.faint).Padding(5, 10, 5, 30)
	}
}

func (a *app) sessionRow(c *ui.Context, projectPath string, session pi.Session, p palette) {
	t := c.Theme()
	selected := a.activeSession == session.Path
	chat := a.chats[session.Path]
	busy := chat != nil && chat.Running
	row := ui.Row(c.Key("session-"+session.Path)).Height(30).Padding(0, 3, 0, 27).Gap(6).AlignItems(ui.Center).Radius(7).Label(session.Title).Cursor(ui.CursorPointer)
	hovered := row.Hovered()
	if selected || hovered {
		row.Background(p.selected)
	}
	row.Children(func() {
		text := ui.Text(c, session.Title).FontSize(12.5).SingleLine().Grow(1).MinWidth(0)
		if selected {
			text.TextColor(t.Text).FontWeight(500)
		} else {
			text.TextColor(t.TextMuted)
		}
		if busy {
			ui.Spinner(c).Size(10, 10).Hidden(hovered)
		}
		archive := glyphButton(c, iconArchive, "Archive "+session.Title, "Archive chat").Hidden(!hovered)
		if archive.Clicked() {
			a.setArchived(session.Path, true)
		}
	})
	if row.Clicked() {
		a.openExistingSession(projectPath, session.Path, true)
	}
	row.ContextMenu(func(m *ui.Menu) {
		if m.Item("Copy path").Chosen() {
			mygo.Clipboard.WriteText(session.Path)
		}
		m.Separator()
		if m.Item("Archive chat").Chosen() {
			a.setArchived(session.Path, true)
		}
	})
}

func (a *app) content(c *ui.Context, p palette) {
	t := c.Theme()
	chat := a.activeChat()
	ui.Column(c).Grow(1).FillHeight().MinWidth(0).Background(t.Background).Children(func() {
		chatPane := func() {
			ui.Column(c).Fill().Children(func() {
				a.chatHeader(c, chat, p)
				ui.Box(c).Height(1).Background(p.line)
				if a.catalogIssue != "" || a.appError != "" {
					issue := firstNonempty(a.catalogIssue, a.appError)
					ui.Text(c, issue).FontSize(12).TextColor(t.Danger).Padding(8, 20).Background(t.Danger.Alpha(0.08)).FillWidth()
				}
				if chat == a.blankChat {
					a.emptyState(c)
				} else {
					a.conversation(c, chat)
				}
				a.composer(c, chat, p)
			})
		}
		if chat.terminalOpen {
			a.clampTerminalShare(c)
			ui.SplitVerticalPercent(c, &a.chatShare, chatPane, func() {
				a.terminalPane(c, p)
			}).SplitReset(70).Grow(1).Bind(&a.terminalSplit)
		} else {
			chatPane()
		}
	})
}

func (a *app) clampTerminalShare(c *ui.Context) {
	total := a.terminalSplit.Bounds(c).H
	if total <= 1 {
		_, height := c.Size()
		total = height - maxFloat(c.TitleBar().Height, 48)
	}
	if total <= 1 {
		return
	}
	maxTerminal := terminalMaxSize
	if room := total - chatMinHeight; room < maxTerminal {
		maxTerminal = max(room, terminalMinSize)
	}
	maxTerminal = min(maxTerminal, total)
	minTerminal := min(terminalMinSize, maxTerminal)
	terminal := min(max(total*(100-a.chatShare)/100, minTerminal), maxTerminal)
	share := min(max((total-terminal)*100/total, 5), 95)
	if math.Abs(float64(share-a.chatShare)) > 0.01 {
		a.chatShare = share
	}
}

func (a *app) chatHeader(c *ui.Context, chat *chatState, p palette) {
	t := c.Theme()
	title := ""
	if chat != a.blankChat && chat.Path != "" {
		title = a.sessionTitle(chat)
	}
	projectName := "Pi"
	for _, project := range a.projects {
		if project.Path == a.activeProject {
			projectName = project.Name
		}
	}
	bar := c.TitleBar()
	headerLeft := float32(14)
	if !a.sidebarOpen {
		headerLeft += bar.Left
	}
	ui.Row(c).Height(maxFloat(bar.Height, 48)).Padding(0, bar.Right+22, 0, headerLeft).AlignItems(ui.Center).Gap(10).DragWindow().Children(func() {
		toggleLabel := "Hide sidebar"
		if !a.sidebarOpen {
			toggleLabel = "Show sidebar"
		}
		sidebarToggle := glyphButton(c, iconPanelLeft, toggleLabel, toggleLabel+" · Cmd+B")
		if sidebarToggle.Clicked() {
			a.toggleSidebar()
		}
		ui.Row(c).Grow(1).MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
			ui.Text(c, projectName).FontSize(13).Bold().SingleLine()
			if title != "" {
				ui.Text(c, title).FontSize(13).TextColor(t.TextMuted).SingleLine().MinWidth(0)
			}
		})
		if chat.Loading || chat.Running {
			ui.Spinner(c).Size(11, 11)
			label := chat.Status
			if label == "" {
				label = "Working"
				if chat.Loading {
					label = "Loading"
				}
			}
			ui.Text(c, label).FontSize(11).TextColor(p.faint)
		}
		if chat != a.blankChat && chat.Path != "" {
			a.branchPicker(c, chat)
		}
		terminalLabel := "Show terminal"
		if chat.terminalOpen {
			terminalLabel = "Hide terminal"
		}
		toggle := glyphButton(c, iconTerminal, terminalLabel, terminalLabel+" · "+terminalShortcutLabel()).Disabled(chat.ProjectPath == "")
		if toggle.Clicked() {
			a.toggleTerminal()
		}
	})
	if chat.BranchError != "" {
		ui.Text(c, chat.BranchError).FontSize(12).TextColor(t.Danger).Padding(0, 16, 6, 16)
	}
}

func (a *app) terminalPane(c *ui.Context, p palette) {
	chat := a.activeChat()
	state := a.showTerminal(chat)
	t := c.Theme()
	ui.Box(c).Height(1).Background(p.line)
	ui.Column(c).FillWidth().FillHeight().MinHeight(180).Background(p.inset).Children(func() {
		ui.Row(c).Height(34).Padding(0, 12, 0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			icon(c, iconTerminal, 13, t.TextMuted)
			if state == nil {
				ui.Text(c, "Add a project to open a terminal").FontSize(11).TextColor(t.TextMuted).SingleLine().Grow(1).MinWidth(0)
			} else {
				a.terminalTabs(c, chat, p)
				add := glyphButton(c.Key("terminal-add-"+chat.ID), iconPlus, "New terminal tab", "New terminal tab").Shrink(0)
				if add.Clicked() {
					if created := a.newTerminalTab(chat); created != nil {
						a.terminalFocus = created.id
					}
				}
				ui.Box(c.Key("terminal-spacer")).Grow(1)
				if state.exited {
					restart := textButton(c, "Restart").AlignSelf(ui.Center).Tooltip("Start a new shell")
					if restart.Clicked() {
						a.restartTerminal(chat)
					}
				}
			}
			close := glyphButton(c, iconClose, "Hide terminal", "Hide terminal · "+terminalShortcutLabel())
			if close.Clicked() {
				a.toggleTerminal()
			}
		})
		if !chat.terminalOpen {
			return
		}
		// The header may have switched or added a tab.
		state = a.showTerminal(chat)
		if state == nil {
			ui.Text(c, "Add a project folder to open a shell in it.").FontSize(12).TextColor(t.TextMuted).Padding(0, 16, 12, 16)
			return
		}
		if state.error != "" {
			retry := textButton(c, "Retry")
			if retry.Clicked() {
				a.restartTerminal(chat)
			}
			ui.Text(c, state.error).FontSize(12).TextColor(t.Danger).Padding(0, 16, 12, 16)
			return
		}
		terminal.View(c, state.term).Fill().FocusBind(&a.terminalFocus, state.id)
	})
}

func (a *app) terminalTabs(c *ui.Context, chat *chatState, p palette) {
	if chat == nil || len(chat.terminals) == 0 {
		return
	}
	t := c.Theme()
	if chat.terminalTab >= 0 && chat.terminalTab < len(chat.terminals) {
		label := terminalTabLabel(chat.terminals[chat.terminalTab])
		if label != chat.terminalLabel {
			if chat.terminalTab == len(chat.terminals)-1 && (chat.terminalFollow || chat.terminalScroll.X >= chat.terminalMaxX-0.5) {
				chat.terminalFollow = true
			}
			chat.terminalLabel = label
		}
	}
	if chat.terminalFollow {
		chat.terminalScroll.X = math.MaxFloat32
		chat.terminalScroll.Y = 0
		chat.terminalFollow = false
	}
	// Follow the end as tab labels change, unless the user scrolled away.
	if chat.terminalScroll.MaxX != chat.terminalMaxX {
		if chat.terminalMaxX > 0 && chat.terminalScroll.X >= chat.terminalMaxX-0.5 {
			chat.terminalScroll.X = math.MaxFloat32
		}
		chat.terminalMaxX = chat.terminalScroll.MaxX
	}
	ui.ScrollHorizontal(c).Role(ui.RoleTabList).Label("Terminal tabs").TrackScroll(&chat.terminalScroll).Shrink(1).MinWidth(0).Scrollbars(false).Gap(4).Children(func() {
		for i, state := range chat.terminals {
			selected := i == chat.terminalTab
			label := terminalTabLabel(state)
			tab := ui.Row(c.Key("terminal-tab-"+state.id)).Focusable().Role(ui.RoleTab).AccessSelected(selected).Label(label).Tooltip(terminalTabTooltip(state)).Height(26).Padding(0, 7).Radius(6).Gap(4).AlignItems(ui.Center).Shrink(0).Cursor(ui.CursorPointer)
			hovered := tab.Hovered()
			if selected {
				tab.Background(p.selected)
			} else if hovered {
				tab.Background(t.SurfaceHover)
			}
			closed := false
			tab.Children(func() {
				color := t.TextMuted
				if selected {
					color = t.Text
				}
				ui.Text(c, label).FontSize(11.5).TextColor(color).SingleLine()
				close := smallGlyphButton(c.Key("terminal-close-"+state.id), iconClose, "Close "+label, "Close terminal")
				show := hovered || tab.FocusVisible() || close.Focused()
				close.IgnoreInput(!show).AccessHidden(!show)
				if !show {
					close.Opacity(0)
				}
				if close.Clicked() {
					a.closeTerminalTab(chat, i)
					closed = true
				}
			})
			tab.ContextMenu(func(m *ui.Menu) {
				if m.Item("Close terminal").Chosen() {
					a.closeTerminalTab(chat, i)
				}
			})
			if !closed && (tab.Clicked() || tab.Shortcut(0, ui.KeyEnter) || tab.Shortcut(0, ui.KeySpace)) {
				chat.terminalTab = i
				a.terminalFocus = state.id
			}
		}
	})
}

func terminalTabLabel(state *terminalState) string {
	label := state.title
	if label == "" || label == "Shell exited" {
		label = fmt.Sprintf("Terminal %d", state.number)
	}
	runes := []rune(label)
	if len(runes) > 24 {
		label = string(runes[:23]) + "…"
	}
	return label
}

func terminalTabTooltip(state *terminalState) string {
	tip := fmt.Sprintf("Terminal %d", state.number)
	if state.title != "" {
		tip += " · " + state.title
	}
	return tip + " · Right-click to close"
}

func terminalShortcutLabel() string {
	return shortcutLabel("J") + " · Ctrl+`"
}

func (a *app) terminalTextKey(k ui.TextKey) bool {
	if k.Key == ui.KeyBackquote && k.Mods == ui.Ctrl {
		if a.activeProject != "" {
			a.toggleTerminal()
		}
		return true
	}
	return false
}

func shortcutLabel(key string) string {
	if ui.Cmd == ui.Super {
		return "Cmd+" + key
	}
	return "Ctrl+" + key
}

func (a *app) sessionTitle(chat *chatState) string {
	for _, session := range a.sessions[chat.ProjectPath] {
		if session.Path == chat.Path {
			return session.Title
		}
	}
	for _, message := range chat.Messages {
		if message.Role == "user" {
			return pi.CleanTitle(userMessageText(message))
		}
	}
	return "New chat"
}

func (a *app) emptyState(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Gap(14).Padding(32, 32, 80, 32).Children(func() {
		ui.Text(c, "What should we work on?").FontSize(27)
		ui.Text(c, "Add a project folder, then talk to pi about the code inside it.").FontSize(13).TextColor(t.TextMuted)
		if ui.Button(c, "Add project").Clicked() {
			a.addOpen = true
		}
	})
}

func (a *app) conversation(c *ui.Context, chat *chatState) {
	t := c.Theme()
	if chat.Loading && len(chat.Messages) == 0 {
		ui.Row(c).Grow(1).Center().Gap(10).Children(func() {
			ui.Spinner(c).Size(18, 18)
			ui.Text(c, "Loading chat").TextColor(t.TextMuted)
		})
		return
	}
	items := a.visibleItems(chat)
	if len(items) == 0 {
		projectName := "Pi"
		for _, project := range a.projects {
			if project.Path == a.activeProject {
				projectName = project.Name
			}
		}
		ui.Column(c).Grow(1).Center().Padding(18, 24, 28, 24).Children(func() {
			ui.Text(c, "What should we work on in "+projectName+"?").FontSize(24).TextAlign(ui.Center)
		})
		return
	}
	chat.list.Key = func(i int) any { return items[i].ID }
	chat.list.Label = func(i int) string {
		if len(items[i].Messages) > 0 {
			if items[i].Kind == itemUser {
				return pi.CleanTitle(userMessageText(items[i].Messages[0]))
			}
			return pi.CleanTitle(messageText(items[i].Messages[0]))
		}
		return "Assistant turn"
	}
	chat.list.FollowEnd = true
	chat.list.FollowAnimation = &ui.Smooth
	ui.Column(c).Grow(1).FillWidth().Children(func() {
		if chat.VisibleCount < len(buildTimeline(chat.Messages)) {
			more := textButton(c, "Show earlier messages")
			if more.Clicked() {
				chat.list.HoldPlace()
				chat.VisibleCount += pageSize
			}
			more.Margin(8, 0, 0, 0)
		}
		ui.List(c, &chat.list, len(items), func(i int) {
			item := items[i]
			ui.Row(c).Justify(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MaxWidth(contentMaxWidth).MinWidth(0).Children(func() {
					switch item.Kind {
					case itemUser:
						a.userMessage(c, chat, item.Messages[0])
					case itemTurn:
						a.assistantTurn(c, chat, item)
					default:
						a.noteMessage(c, item.Messages[0])
					}
				})
			})
		}).Grow(1).Padding(16, 24, 4, 24).Gap(12).Justify(ui.End)
	})
}

func (a *app) userMessage(c *ui.Context, chat *chatState, message pi.Message) {
	t := c.Theme()
	pendingSteer := chat.isPendingSteer(message.ID)
	if a.edit != nil && a.edit.MessageID == message.ID && a.edit.ChatID == chat.ID {
		ui.Column(c).Gap(8).Padding(10, 13, 8, 13).Radius(17).Background(t.Surface).Children(func() {
			input := ui.TextAreaBase(c.Key("edit-"+chat.ID+"-"+message.ID), &a.edit.Draft).Label("Edit message").Lines(1, 8).FillWidth().Padding(2).AutoFocus()
			input.Background(ui.Transparent).Border(0, ui.Transparent).FontSize(14.5)
			input.OnTextKey(func(k ui.TextKey) bool {
				if a.terminalTextKey(k) {
					return true
				}
				if k.Key == ui.KeyEnter && k.Mods == 0 && !a.edit.Saving && strings.TrimSpace(k.Text()) != "" {
					a.edit.Draft = k.Text()
					a.saveEditedMessage()
					return true
				}
				return false
			})
			ui.Row(c).Height(30).Gap(8).Justify(ui.End).Children(func() {
				ui.Button(c, "Cancel").Disabled(a.edit.Saving).OnClick(func() {
					a.edit = nil
				})
				save := ui.PrimaryButton(c, "Send").Disabled(a.edit.Saving || strings.TrimSpace(a.edit.Draft) == "")
				if save.Clicked() {
					a.saveEditedMessage()
				}
			})
		})
		return
	}
	ui.Row(c).Justify(ui.End).AlignItems(ui.Start).Children(func() {
		messageRow := ui.Column(c).AlignSelf(ui.End).MaxWidth(650).Gap(3)
		hovered := messageRow.Hovered()
		messageRow.Children(func() {
			a.messageImages(c, message)
			bubble := ui.Column(c).AlignSelf(ui.End).Padding(9, 13).Radius(17).Background(t.Surface)
			bubble.Children(func() {
				ui.Text(c, userMessageText(message)).FontSize(14.5).LineHeight(1.5).Selectable()
			})
			bubble.ContextMenu(func(m *ui.Menu) {
				if m.Item("Copy message").Chosen() {
					a.copyMessage(message)
				}
				if m.Item("Edit message").Disabled(chat.Running || chat.Loading || pendingSteer).Chosen() {
					a.beginEdit(chat, message)
				}
			})
			ui.Row(c).Gap(2).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				if pendingSteer {
					ui.Text(c, "Queued for the next step").FontSize(10.5).TextColor(t.TextMuted).Margin(0, 0, 0, 3)
				}
				copyIcon := iconCopy
				if a.copiedMessageID == message.ID {
					copyIcon = iconCheck
				}
				copy := glyphButton(c, copyIcon, "Copy message", "Copy")
				if !hovered {
					copy.Invisible()
				}
				if copy.Clicked() {
					a.copyMessage(message)
				}
				edit := glyphButton(c, iconCompose, "Edit message", "Edit").Disabled(chat.Running || chat.Loading || pendingSteer)
				if !hovered {
					edit.Invisible()
				}
				if edit.Clicked() {
					a.beginEdit(chat, message)
				}
				if stamp := pi.TimeLabel(message.Timestamp); stamp != "" {
					ui.Text(c, stamp).FontSize(10.5).TextColor(t.TextMuted).Margin(0, 0, 0, 3)
				}
			})
		})
	})
}

func userMessageText(message pi.Message) string {
	parts := make([]string, 0, len(message.Content))
	for _, block := range message.Content {
		if block.Type != "text" || block.Text == "" {
			continue
		}
		var lines []string
		for line := range strings.Lines(block.Text) {
			if strings.HasPrefix(strings.TrimSpace(line), "[Image: ") {
				continue
			}
			lines = append(lines, line)
		}
		if text := strings.TrimSpace(strings.Join(lines, "")); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}

func (a *app) messageImages(c *ui.Context, message pi.Message) {
	for i, block := range message.Content {
		if block.Type != "image" || block.Data == "" {
			continue
		}
		data, err := base64.StdEncoding.DecodeString(block.Data)
		if err != nil {
			continue
		}
		source, err := ui.DecodeImage(data)
		if err != nil {
			continue
		}
		image := ui.Image(c.Key("message-image-"+message.ID+fmt.Sprint(i)), source).MaxWidth(320).MaxHeight(320).Fit(ui.Contain).Radius(12).AlignSelf(ui.End).Label("View image attachment").Cursor(ui.CursorPointer)
		width, height := ui.ImageSize(source)
		if width > 0 && height > 0 {
			scale := min(float32(1), 320/width, 320/height)
			image.Size(width*scale, height*scale)
		}
		image.Margin(0, 0, 5, 0)
		if image.Clicked() {
			a.imagePreview = &imagePreview{open: true, source: source}
		}
	}
}

func (a *app) imagePreviewDialog(c *ui.Context, windowWidth float32) {
	preview := a.imagePreview
	ui.DialogBase(c, &preview.open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, 0.45))
		windowHeight := float32(0)
		_, windowHeight = c.Size()
		width, height := ui.ImageSize(preview.source)
		scale := float32(1)
		if width > 0 && height > 0 {
			scale = min(scale, (windowWidth*0.86)/width, (windowHeight*0.78)/height)
		}
		panel.Children(func() {
			ui.Image(c, preview.source).Size(width*scale, height*scale).Fit(ui.Contain).Radius(12).Label("Image preview")
			close := ui.ButtonBase(c).Label("Close image preview").Tooltip("Close · Esc").Size(28, 28).Radius(14).
				Background(ui.RGBA(0, 0, 0, 0.65)).Center().Attach(ui.AnchorTopRight, ui.AnchorCenter).Top(-16).Right(-16)
			close.Children(func() { icon(c, iconClose, 15, ui.Hex("#ffffff")) })
			if close.Clicked() {
				preview.open = false
			}
		})
	})
}

func (a *app) assistantTurn(c *ui.Context, chat *chatState, turn displayItem) {
	t := c.Theme()
	turnRow := ui.Column(c).Gap(8).FillWidth()
	hovered := turnRow.Hovered()
	latest := isLastTimelineItem(chat, turn.ID)
	completed := !chat.Running && !chat.Loading && chat.LiveID == ""
	showActions := (!latest && hovered) || (latest && completed)
	active := latest && !completed
	blocks := workBlocks(turn)
	var finalText *workBlock
	if !active {
		if index := lastTextBlock(blocks); index >= 0 {
			last := blocks[index]
			finalText = &last
			blocks = append(blocks[:index:index], blocks[index+1:]...)
		}
	}
	turnRow.Children(func() {
		a.workDetails(c, chat, turn, blocks, active)
		if finalText != nil {
			a.assistantText(c, chat, turn, *finalText)
		}
		for _, message := range turn.Messages {
			if message.StopReason == "error" || message.StopReason == "aborted" {
				errorText := firstNonempty(message.ErrorMessage, map[string]string{"aborted": "Stopped", "error": "pi could not finish this response"}[message.StopReason])
				ui.Text(c, errorText).FontSize(12).TextColor(t.Danger)
			}
		}
		if chat.LiveID != "" && latest && messageText(lastAssistant(turn.Messages)) == "" {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Spinner(c).Size(14, 14)
				ui.Text(c, firstNonempty(chat.Status, "Thinking…")).FontSize(13).TextColor(t.TextMuted)
			})
		}
		ui.Row(c).Gap(2).AlignItems(ui.Center).Children(func() {
			copyIcon := iconCopy
			if a.copiedMessageID == turn.ID {
				copyIcon = iconCheck
			}
			copy := glyphButton(c, copyIcon, "Copy message", "Copy")
			if !showActions {
				copy.Invisible()
			}
			if copy.Clicked() {
				a.copyText(turn.ID, turnText(turn))
			}
			fork := glyphButton(c, iconBranch, "Fork response into a new chat", "Fork into new chat").Disabled(chat.Running || a.forkingTurnID != "")
			if !showActions {
				fork.Invisible()
			}
			if fork.Clicked() {
				a.forkTurn(chat, turn)
			}
			if stamp := pi.TimeLabel(lastTimestamp(turn.Messages)); stamp != "" {
				stampText := ui.Text(c, stamp).FontSize(10).TextColor(t.TextMuted)
				if !showActions {
					stampText.Invisible()
				}
			}
		})
	})
}

// isLastTimelineItem reports whether id belongs to the newest timeline item. A
// message just sent is the newest item until its response starts, so the turn
// before it stops counting as the live turn for that window.
func isLastTimelineItem(chat *chatState, id string) bool {
	items := buildTimeline(chat.Messages)
	if len(items) == 0 {
		return false
	}
	return items[len(items)-1].ID == id
}

func lastAssistant(messages []pi.Message) pi.Message {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "assistant" {
			return messages[i]
		}
	}
	return pi.Message{}
}

func lastTimestamp(messages []pi.Message) int64 {
	var timestamp int64
	for _, message := range messages {
		if message.Timestamp > timestamp {
			timestamp = message.Timestamp
		}
	}
	return timestamp
}

func turnText(turn displayItem) string {
	var parts []string
	for _, message := range turn.Messages {
		if message.Role == "assistant" && messageText(message) != "" {
			parts = append(parts, messageText(message))
		}
	}
	return strings.Join(parts, "\n\n")
}

type workBlockKind int

const (
	workText workBlockKind = iota
	workThinking
	workTool
)

type workBlock struct {
	key     string
	kind    workBlockKind
	message pi.Message
	text    string
	call    *pi.ContentBlock
}

// workBlocks retains the provider's content order across text, thinking and
// tool calls. A turn can contain several assistant messages and several text
// blocks separated by tool calls.
func workBlocks(turn displayItem) []workBlock {
	var blocks []workBlock
	for _, message := range turn.Messages {
		for index, block := range message.Content {
			switch {
			case block.Type == "text" && block.Text != "":
				blocks = append(blocks, workBlock{key: turn.Key + ":text:" + message.ID + fmt.Sprint(index), kind: workText, message: message, text: block.Text})
			case block.Type == "thinking" && strings.TrimSpace(block.Thinking) != "":
				blocks = append(blocks, workBlock{key: turn.Key + ":thinking:" + message.ID + fmt.Sprint(index), kind: workThinking, message: message, text: block.Thinking})
			case block.Type == "toolCall":
				copy := block
				blocks = append(blocks, workBlock{key: turn.Key + ":tool:" + firstNonempty(block.ID, message.ID+fmt.Sprint(index)), kind: workTool, message: message, call: &copy})
			}
		}
	}
	return blocks
}

func lastTextBlock(blocks []workBlock) int {
	for index := len(blocks) - 1; index >= 0; index-- {
		if blocks[index].kind == workText {
			return index
		}
	}
	return -1
}

func (a *app) assistantText(c *ui.Context, chat *chatState, turn displayItem, block workBlock) {
	body := ui.Column(c).FillWidth().Selectable()
	body.Children(func() {
		if chat.LiveID == block.message.ID {
			markdown.Stream(c, block.text, &a.md)
		} else {
			markdown.View(c, block.text, &a.md)
		}
	})
	body.ContextMenu(func(m *ui.Menu) {
		if m.Item("Copy response").Chosen() {
			a.copyMessage(block.message)
		}
		if m.Item("Fork from this response").Disabled(chat.Running || a.forkingTurnID != "").Chosen() {
			a.forkTurn(chat, turn)
		}
		m.Separator()
		m.EditItems()
	})
}

func (a *app) workDetails(c *ui.Context, chat *chatState, turn displayItem, blocks []workBlock, live bool) {
	t := c.Theme()
	if len(blocks) == 0 {
		return
	}
	// A text-only streaming response needs no work-details wrapper yet.
	if live {
		hasWork := false
		for _, block := range blocks {
			if block.kind != workText {
				hasWork = true
				break
			}
		}
		if !hasWork {
			for _, block := range blocks {
				a.assistantText(c, chat, turn, block)
			}
			return
		}
	}
	collapsed := chat.Collapsed[turn.Key] && !live
	tools, thinking, duration := 0, false, 0.0
	for _, block := range blocks {
		switch block.kind {
		case workTool:
			tools++
		case workThinking:
			thinking = true
		}
	}
	for _, message := range turn.Messages {
		duration += message.DurationMS
	}
	toggle := ui.ButtonBase(c).Label(map[bool]string{true: "Expand work details", false: "Collapse work details"}[collapsed]).Padding(2, 0).Gap(5).Radius(5)
	toggle.AlignSelf(ui.Start).Justify(ui.Start).Children(func() {
		iconName := iconChevronDown
		if collapsed {
			iconName = iconChevronRight
		}
		icon(c, iconName, 12, t.TextMuted)
		ui.Text(c, "Work details").FontSize(12).TextColor(t.TextMuted)
		if thinking {
			ui.Text(c, "· Thinking").FontSize(12).TextColor(t.TextMuted)
		}
		if tools > 0 {
			label := fmt.Sprintf("· %d tools", tools)
			if tools == 1 {
				label = "· 1 tool"
			}
			ui.Text(c, label).FontSize(12).TextColor(t.TextMuted)
		}
		if duration > 0 {
			ui.Text(c, "· "+durationLabel(duration)).FontSize(12).TextColor(t.TextMuted)
		}
		if live {
			ui.Spinner(c).Size(10, 10)
		}
	})
	if toggle.Clicked() {
		chat.list.HoldPlace()
		chat.Collapsed[turn.Key] = !collapsed
		if collapsed {
			chat.ExpandedBlocks = map[string]bool{}
		}
	}
	if collapsed {
		return
	}
	ui.Column(c).Gap(6).Margin(0, 0, 4, 0).Children(func() {
		for _, block := range blocks {
			block := block
			switch block.kind {
			case workText:
				a.assistantText(c, chat, turn, block)
			case workThinking:
				a.thinkingCard(c, chat, block, chat.ExpandedBlocks[block.key])
			case workTool:
				a.toolCard(c, chat, block, chat.ExpandedBlocks[block.key])
			}
		}
	})
}

func (a *app) workCardHeader(c *ui.Context, label, tooltip string, expanded bool, failed bool) ui.Element {
	t := c.Theme()
	color := t.TextMuted
	if failed {
		color = t.Danger
	}
	header := ui.ButtonBase(c).Label(label).Tooltip(tooltip).MinHeight(30).Padding(6, 8).Gap(6).Radius(8).Justify(ui.Start).FillWidth()
	header.Children(func() {
		chevron := iconChevronRight
		if expanded {
			chevron = iconChevronDown
		}
		icon(c, chevron, 11, color)
	})
	return header
}

func (a *app) thinkingCard(c *ui.Context, chat *chatState, block workBlock, expanded bool) {
	t := c.Theme()
	summary := oneLine(block.text, 120)
	card := ui.Column(c).Radius(8).Background(t.Background).Border(1, t.Border).Clip()
	card.Children(func() {
		header := a.workCardHeader(c, "Expand thinking "+summary, summary, expanded, false)
		header.Children(func() {
			ui.Text(c, summary).FontSize(11.5).TextColor(t.TextMuted).SingleLine().Grow(1).MinWidth(0)
		})
		if header.Clicked() {
			chat.list.HoldPlace()
			chat.ExpandedBlocks[block.key] = !expanded
		}
		if expanded {
			ui.Text(c, block.text).Selectable().FontSize(12).LineHeight(1.5).TextColor(t.TextMuted).Padding(0, 10, 9, 10).FillWidth()
		}
	})
}

func (a *app) toolCard(c *ui.Context, chat *chatState, block workBlock, expanded bool) {
	t := c.Theme()
	call := block.call
	run := chat.ToolRuns[call.ID]
	args := call.Arguments
	if run.Args != nil {
		args = run.Args
	}
	summary := summarizeArguments(args)
	failed := run.IsError
	textColor := t.Text
	if failed {
		textColor = t.Danger
	}
	headerLabel := firstNonempty(call.Name, "tool") + " " + oneLine(summary, 70)
	card := ui.Column(c).Radius(8).Background(t.Background).Border(1, t.Border).Clip()
	card.Children(func() {
		header := a.workCardHeader(c, headerLabel, oneLine(summary, 160), expanded, failed)
		header.Children(func() {
			if run.Running {
				ui.Spinner(c).Size(11, 11)
			}
			ui.Text(c, firstNonempty(call.Name, "tool")).FontSize(11.5).Bold().TextColor(textColor)
			ui.Text(c, summary).FontSize(11.5).TextColor(textColor).SingleLine().Grow(1).MinWidth(0).Margin(0, 0, 0, 6)
			if run.DurationMS > 0 {
				ui.Text(c, durationLabel(run.DurationMS)).FontSize(10.5).TextColor(t.TextMuted)
			}
		})
		if header.Clicked() {
			chat.list.HoldPlace()
			chat.ExpandedBlocks[block.key] = !expanded
		}
		if expanded {
			detail := strings.TrimSpace(run.Result)
			if detail == "" {
				if run.Running {
					detail = "Running…"
				} else {
					detail = "No output"
				}
			}
			ui.Scroll(c).MaxHeight(180).FillWidth().Children(func() {
				ui.Text(c, clipText(detail, 12000)).Selectable().Font("monospace").FontSize(10.5).LineHeight(1.4).TextColor(textColor).Padding(0, 10, 9, 10).FillWidth()
			})
		}
	})
}

func durationLabel(milliseconds float64) string {
	if milliseconds < 1000 {
		return fmt.Sprintf("%dms", max(1, int(milliseconds+0.5)))
	}
	seconds := int(milliseconds/1000 + 0.5)
	hours, minutes, seconds := seconds/3600, seconds%3600/60, seconds%60
	switch {
	case hours > 0 && minutes > 0:
		return fmt.Sprintf("%dh %dm", hours, minutes)
	case hours > 0:
		return fmt.Sprintf("%dh", hours)
	case minutes > 0 && seconds > 0:
		return fmt.Sprintf("%dm %ds", minutes, seconds)
	case minutes > 0:
		return fmt.Sprintf("%dm", minutes)
	}
	return fmt.Sprintf("%.1fs", milliseconds/1000)
}

func summarizeArguments(args map[string]any) string {
	if len(args) == 0 {
		return ""
	}
	for _, key := range []string{"command", "path", "file_path", "pattern", "query", "url", "description", "prompt", "name"} {
		if value, ok := args[key].(string); ok && strings.TrimSpace(value) != "" {
			return value
		}
	}
	data, _ := json.Marshal(args)
	return string(data)
}

func clipText(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) > limit {
		return text[:limit] + "…"
	}
	return text
}

func oneLine(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > limit {
		return text[:limit] + "…"
	}
	return text
}

func (a *app) noteMessage(c *ui.Context, message pi.Message) {
	t := c.Theme()
	text := messageText(message)
	if message.Summary != "" {
		text = message.Summary
	}
	label := "Session note"
	if message.Role == "compactionSummary" {
		label = "Context compacted"
	} else if message.Role == "branchSummary" {
		label = "Branch summary"
	} else if message.CustomType != "" {
		label = message.CustomType
	}
	ui.Column(c).Gap(5).Padding(10, 12).Radius(8).Background(t.Text.Alpha(0.035)).Children(func() {
		ui.Text(c, label).FontSize(11).Bold().TextColor(t.TextMuted)
		if text != "" {
			ui.Text(c, text).Selectable().FontSize(12).TextColor(t.TextMuted)
		}
	})
}

func (a *app) composer(c *ui.Context, chat *chatState, p palette) {
	t := c.Theme()
	enabled := chat != a.blankChat && a.activeProject != ""
	// submit routes one composer action: steer the running turn, queue after
	// it, or start a fresh turn when idle.
	submit := func(text string, after bool) {
		switch {
		case !chat.Running:
			a.send(chat, text)
		case after:
			a.followUp(chat, text)
		default:
			a.steer(chat, text)
		}
	}
	ui.Column(c).Padding(8, 22, 22, 22).Children(func() {
		ui.Row(c).Justify(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MaxWidth(contentMaxWidth).Children(func() {
				if chat.Error != "" {
					ui.Text(c, chat.Error).FontSize(12).TextColor(t.Danger).FillWidth().Padding(0, 2, 8, 2)
				}
				a.queueBar(c, chat, p)
				composer := ui.Column(c).Padding(7, 10).Radius(18).Background(p.field).Border(1, t.Border).Shadow(0, 8, 28, 0, ui.RGBA(0, 0, 0, 0.07))
				if composer.FileDragOver() {
					composer.BorderColor(t.Focus)
				}
				if paths := composer.DroppedFiles(); enabled && len(paths) > 0 && !chat.pickingImages {
					a.attachImagePaths(chat, paths)
				}
				composer.Children(func() {
					a.attachments(c, chat)
					placeholder := "Ask pi to build, debug, or explain…"
					for _, project := range a.projects {
						if project.Path == a.activeProject {
							placeholder = "Ask pi about " + project.Name + "…"
						}
					}
					if chat.Running {
						placeholder = "Steer this turn · Enter sends, Alt+Enter queues after"
					}
					input := ui.TextAreaBase(c.Key("composer-"+chat.ID), &chat.InputDraft).Label("Message pi").Placeholder(placeholder).Lines(1, 8).FillWidth().MinHeight(26).MaxHeight(140).Padding(5, 4).Bind(&a.draftFocus)
					// Only a box with no chat takes no input: a turn that is still starting
					// keeps the focus, the caret and what the user types for it.
					input.Background(ui.Transparent).Border(0, ui.Transparent).Disabled(!enabled)
					services := c.Services()
					input.OnPaste(func(string) bool {
						data := services.ReadClipboardData(transfer.PNG, transfer.FileList, transfer.URIList)
						if len(data.Items()) == 0 {
							return false
						}
						for _, item := range data.Items() {
							if bytes, err := item.Read(transfer.PNG); err == nil {
								a.appendImageData(chat, bytes, "image/png")
								return true
							}
						}
						paths, err := data.Files()
						if err == nil && len(paths) > 0 {
							a.attachImagePaths(chat, paths)
							return true
						}
						return false
					})
					if input.Changed() {
						a.scheduleDraftPersist()
					}
					if chat.draftCaretEnd {
						// Text put back in the box, as an edited queued message, leaves
						// the caret after it rather than before it.
						chat.draftCaretEnd = false
						caret := len([]rune(chat.InputDraft))
						input.SetTextSelection(caret, caret)
						a.draftFocus.Focus()
					}
					input.OnTextKey(func(k ui.TextKey) bool {
						if a.terminalTextKey(k) {
							return true
						}
						if k.Key != ui.KeyEnter {
							return false
						}
						if !enabled || chat.Loading || chat.Starting {
							// The text of a turn that pi has not taken yet stays in the
							// draft; swallowing Enter keeps it from adding a line break.
							return true
						}
						switch {
						case k.Mods == 0:
							text := k.Text()
							k.SetText("")
							submit(text, false)
							return true
						case (k.Mods == ui.Alt || k.Mods == ui.Super || k.Mods == ui.Ctrl) && chat.Running:
							text := k.Text()
							k.SetText("")
							submit(text, true)
							return true
						}
						return false
					})
					ui.Row(c).Height(30).Gap(7).Padding(0, 0, 0, 2).AlignItems(ui.Center).Children(func() {
						attach := glyphButton(c, iconPaperclip, "Attach images", "Attach images").Disabled(!enabled || chat.pickingImages)
						if attach.Clicked() {
							a.chooseImages(chat)
						}
						a.modelPicker(c)
						a.thinkingPicker(c)
						if a.gitBranch != "" {
							ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
								icon(c, iconBranch, 12, p.faint)
								ui.Text(c, a.gitBranch).FontSize(10.5).TextColor(p.faint).SingleLine().MaxWidth(180)
							})
						}
						ui.Spacer(c)
						if chat.Running {
							// The send button turns into stop; steering and queueing stay
							// on the keyboard.
							stop := ui.ButtonBase(c).Label("Stop").Tooltip("Stop · Esc").Size(30, 30).Radius(15).Background(t.Text)
							stop.Children(func() { icon(c, iconStop, 14, t.Background) })
							if stop.Clicked() {
								a.stop(chat)
							}
						} else {
							empty := strings.TrimSpace(chat.InputDraft) == "" && len(chat.Images) == 0
							send := ui.ButtonBase(c).Label("Send").Tooltip("Send · Enter").Size(30, 30).Radius(15).Background(t.Text).Disabled(!enabled || empty || chat.Loading)
							send.Children(func() { icon(c, iconArrowUp, 15, t.Background) })
							if send.Clicked() {
								submit(chat.InputDraft, false)
							}
						}
					})
				})
			})
		})
	})
}

func (a *app) attachments(c *ui.Context, chat *chatState) {
	if len(chat.Images) == 0 {
		return
	}
	ui.ScrollHorizontal(c).TrackScroll(&chat.attachmentScroll).FillWidth().Gap(9).Padding(5, 3, 8, 3).Scrollbars(false).Children(func() {
		for i := range chat.Images {
			i := i
			thumbnail := ui.Box(c.Key("attachment-"+fmt.Sprint(i))).Size(68, 68).Radius(9).Background(c.Theme().Surface).Clip().Shrink(0)
			hovered := thumbnail.Hovered()
			thumbnail.Children(func() {
				if i < len(chat.imageSources) && chat.imageSources[i] != nil {
					ui.Image(c, chat.imageSources[i]).Size(68, 68).Fit(ui.Cover).Radius(9).Clip().Label("Attached image")
				}
				if hovered {
					ui.Box(c).Absolute().Left(0).Top(0).Width(68).Height(68).Background(ui.RGBA(0, 0, 0, 0.12))
				}
				remove := ui.ButtonBase(c).Label("Remove attached image").Tooltip("Remove image").Size(16, 16).Radius(8).
					Background(ui.RGBA(0, 0, 0, 0.65)).Center().Absolute().Top(4).Right(4)
				if !hovered {
					remove.Opacity(0)
				}
				remove.Children(func() { icon(c, iconClose, 10, ui.Hex("#ffffff")) })
				remove.OnClick(func() {
					chat.Images = append(chat.Images[:i:i], chat.Images[i+1:]...)
					if i < len(chat.imageSources) {
						chat.imageSources = append(chat.imageSources[:i:i], chat.imageSources[i+1:]...)
					}
					a.draftFocus.Focus()
					a.scheduleDraftPersist()
				})
			})
		}
	})
}

func (a *app) chooseImages(chat *chatState) {
	if chat.pickingImages || a.win == nil {
		return
	}
	chat.pickingImages = true
	win := a.win
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: win, Title: "Attach images", Multiple: true,
			Filters: []mygo.FileFilter{{Name: "Images", Extensions: []string{"png", "jpg", "jpeg", "gif", "webp", "bmp"}}},
		})
		a.update(func() {
			chat.pickingImages = false
			if err != nil {
				chat.Error = err.Error()
				return
			}
			a.attachImagePaths(chat, paths)
		})
	}()
}

func (a *app) attachImagePaths(chat *chatState, paths []string) {
	for _, path := range paths {
		go func() {
			data, err := os.ReadFile(path)
			if err != nil {
				return
			}
			mimeType := mime.TypeByExtension(strings.ToLower(filepath.Ext(path)))
			if !strings.HasPrefix(mimeType, "image/") {
				mimeType = http.DetectContentType(data)
			}
			a.update(func() {
				a.appendImageData(chat, data, mimeType)
			})
		}()
	}
}

func (a *app) appendImageData(chat *chatState, data []byte, mimeType string) {
	source, err := ui.DecodeImage(data)
	if err != nil || !strings.HasPrefix(mimeType, "image/") {
		return
	}
	chat.Images = append(chat.Images, pi.Image{Type: "image", Data: base64.StdEncoding.EncodeToString(data), MimeType: mimeType})
	chat.imageSources = append(chat.imageSources, source)
	chat.attachmentScroll.ScrollTo(math.MaxFloat32, 0, ui.Smooth)
	a.draftFocus.Focus()
	a.scheduleDraftPersist()
}

const queueRowHeight = float32(34)

// queueBar shows what waits for the turn above the composer, as one card a
// little narrower than the box it sits on: a row per message with the steer
// that sends it now, an edit and a delete.
func (a *app) queueBar(c *ui.Context, chat *chatState, p palette) {
	rows := chat.queuedRows()
	if len(rows) == 0 {
		return
	}
	t := c.Theme()
	// More rows than fit scroll, so the card keeps the composer its room, and
	// the newest message stays in view as the queue grows.
	const maxRows = 5
	visible := len(rows)
	if visible > maxRows {
		visible = maxRows
	}
	if chat.queueScroll.Y >= chat.queueScroll.MaxY {
		chat.queueScroll.Y = math.MaxFloat32
	}
	ui.Row(c).Justify(ui.Center).PaddingX(26).Children(func() {
		// The card has no bottom edge or corners: it goes straight down behind
		// the composer it belongs to.
		panel := ui.Column(c).FillWidth().Radius(14, 14, 0, 0).Background(p.field).BorderWidth(1, 1, 0, 1).BorderColor(t.Border)
		panel.Children(func() {
			ui.Scroll(c).TrackScroll(&chat.queueScroll).Height(float32(visible) * queueRowHeight).Children(func() {
				ui.Column(c).Children(func() {
					for _, row := range rows {
						a.queueRow(c, chat, p, row)
					}
				})
			})
		})
	})
}

func (a *app) queueRow(c *ui.Context, chat *chatState, p palette, row queuedRow) {
	t := c.Theme()
	text := strings.Join(strings.Fields(row.Text), " ")
	line := ui.Row(c).MinHeight(queueRowHeight).Gap(6).AlignItems(ui.Center).PaddingX(12)
	if text != "" {
		line.Tooltip(text)
	}
	line.Children(func() {
		icon(c, iconSteer, 13, p.faint)
		ui.Text(c, text).FontSize(12.5).TextColor(t.TextMuted).SingleLine().Grow(1).MinWidth(0)
		// Deferred: a row that goes away in the pass that clicked it takes the
		// focus with it, before the composer can take it back.
		textButton(c, "Steer").AlignSelf(ui.Center).Tooltip("Send this message as a steer now").
			OnClick(func() { a.steerQueued(chat, row) })
		glyphButton(c, iconCompose, "Edit queued message", "Edit").
			OnClick(func() { a.editQueued(chat, row) })
		glyphButton(c, iconTrash, "Delete queued message", "Delete").
			OnClick(func() { a.deleteQueued(chat, row) })
	})
}

func (a *app) modelPicker(c *ui.Context) {
	modelName := "No models"
	if model := a.findModel(a.modelKey); model != nil {
		modelName = model.Label()
	} else if !a.modelsLoaded && a.catalogIssue == "" {
		modelName = "Loading models…"
	}
	modelButton := textButton(c, modelName)
	modelButton.Label("Choose model: " + modelName).Tooltip("Choose model")
	modelButton.Children(func() { icon(c, iconChevronDown, 12, c.Theme().TextMuted) })
	modelButton.MaxWidth(260)
	if modelButton.Clicked() {
		a.modelOpen = !a.modelOpen
	}
	ui.PopoverBase(c, modelButton, &a.modelOpen, func(panel ui.Element) {
		panel.AttachTo(modelButton, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(0, 0, 0, 6).Width(300).Padding(4).Radius(12).Background(c.Theme().Background).Border(1, c.Theme().Border).Shadow(0, 8, 28, 0, ui.RGBA(0, 0, 0, 0.15))
		ui.Scroll(c).MaxHeight(380).Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				if len(a.models) == 0 {
					label := "No models available"
					if !a.modelsLoaded && a.catalogIssue == "" {
						label = "Loading models…"
					} else if a.catalogIssue != "" {
						label = oneLine(a.catalogIssue, 70)
					}
					ui.Text(c, label).FontSize(12).TextColor(c.Theme().TextMuted).Padding(8)
				}
				groups := map[string][]pi.Model{}
				var providers []string
				for _, model := range a.models {
					if _, found := groups[model.Provider]; !found {
						providers = append(providers, model.Provider)
					}
					groups[model.Provider] = append(groups[model.Provider], model)
				}
				sort.Strings(providers)
				for groupIndex, provider := range providers {
					if groupIndex > 0 {
						ui.Box(c).Height(1).Margin(4, 4).Background(c.Theme().Border)
					}
					ui.Text(c, strings.ToUpper(provider)).FontSize(10).Bold().TextColor(c.Theme().TextMuted).Padding(7, 6, 3, 6)
					for _, model := range groups[provider] {
						model := model
						option := ui.ButtonBase(c.Key("model-"+model.Key())).Label("Use "+model.Label()).Height(30).Padding(4, 6).Radius(6).Justify(ui.Start).FillWidth()
						hoverBackground(c, option)
						option.Children(func() {
							ui.Text(c, model.Label()).FontSize(12.5).SingleLine().Grow(1).MinWidth(0)
							if model.Key() == a.modelKey {
								icon(c, iconCheck, 12, c.Theme().Text)
							}
						})
						if option.Clicked() {
							a.modelOpen = false
							a.chooseModel(model.Key())
						}
					}
				}
			})
		})
	})
}

func (a *app) thinkingPicker(c *ui.Context) {
	levels := a.thinkingLevels
	if len(levels) == 0 {
		levels = pi.SupportedThinkingLevels(a.findModel(a.modelKey))
	}
	levelName := firstNonempty(a.thinkingLevel, "Thinking")
	thinking := textButton(c, levelName)
	thinking.Label("Thinking level: " + levelName).Tooltip("Thinking level")
	thinking.Children(func() { icon(c, iconChevronDown, 12, c.Theme().TextMuted) })
	if thinking.Clicked() {
		a.thinkingOpen = !a.thinkingOpen
	}
	ui.PopoverBase(c, thinking, &a.thinkingOpen, func(panel ui.Element) {
		panel.AttachTo(thinking, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(0, 0, 0, 6).Width(170).Padding(4).Radius(12).Background(c.Theme().Background).Border(1, c.Theme().Border).Shadow(0, 8, 28, 0, ui.RGBA(0, 0, 0, 0.15))
		ui.Scroll(c).MaxHeight(280).Children(func() {
			ui.Column(c).FillWidth().Children(func() {
				ui.Text(c, "THINKING").FontSize(10).Bold().TextColor(c.Theme().TextMuted).Padding(7, 6, 3, 6)
				for _, level := range levels {
					level := level
					option := ui.ButtonBase(c.Key("thinking-"+level)).Label("Use "+level+" thinking").Height(30).Padding(4, 6).Radius(6).Justify(ui.Start).FillWidth()
					hoverBackground(c, option)
					option.Children(func() {
						ui.Text(c, level).FontSize(12.5).SingleLine().Grow(1)
						if level == a.thinkingLevel {
							icon(c, iconCheck, 12, c.Theme().Text)
						}
					})
					if option.Clicked() {
						a.thinkingOpen = false
						a.chooseThinking(level)
					}
				}
			})
		})
	})
}

func (a *app) addProjectDialog(c *ui.Context) {
	ui.Modal(c, &a.addOpen, func() {
		ui.Column(c).Width(450).Gap(14).Children(func() {
			ui.Text(c, "Add a project").FontSize(20).Bold()
			ui.Text(c, "Choose the folder where pi should work.").FontSize(13).TextColor(c.Theme().TextMuted)
			ui.TextInput(c, &a.addPath).Label("Project folder").Placeholder("~/dev/my-project").AutoFocus().FillWidth()
			if a.addError != "" {
				ui.Text(c, a.addError).FontSize(12).TextColor(c.Theme().Danger)
			}
			ui.Row(c).Gap(8).Children(func() {
				choose := ui.Button(c, "Choose folder…").Disabled(a.picking)
				if choose.Clicked() {
					a.chooseFolder()
				}
				ui.Spacer(c)
				if ui.Button(c, "Cancel").Clicked() {
					a.addOpen, a.addError = false, ""
				}
				add := ui.PrimaryButton(c, "Add project").Disabled(a.picking)
				if add.Clicked() {
					a.addProject(a.addPath)
				}
			})
		})
	})
}

func (a *app) chooseFolder() {
	if a.picking || a.win == nil {
		return
	}
	a.picking = true
	a.addError = ""
	win := a.win
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: "Choose a project folder for pi", Directory: true, CreateDirectories: true})
		a.update(func() {
			a.picking = false
			if err != nil {
				a.addError = err.Error()
				return
			}
			if len(paths) > 0 {
				a.addPath = paths[0]
			}
		})
	}()
}

func (a *app) copyMessage(message pi.Message) { a.copyText(message.ID, messageText(message)) }

func (a *app) copyText(id, text string) {
	if text == "" {
		return
	}
	mygo.Clipboard.WriteText(text)
	a.copiedMessageID, a.copiedAt = id, time.Now()
}

func maxFloat(a, b float32) float32 {
	if a > b {
		return a
	}
	return b
}
