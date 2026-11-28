package app

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/liuzhch1/pi-mygo/internal/pi"
)

type branchRow struct {
	node        *pi.BranchNode
	depth       int
	parentLines []bool
	last        bool
}

func (a *app) branchPicker(c *ui.Context, chat *chatState) {
	t := c.Theme()
	trigger := ui.ButtonBase(c).Label("Session branches").Height(28).Padding(0, 6).Radius(7).AlignItems(ui.Center).Justify(ui.Start).Gap(5)
	hoverBackground(c, trigger)
	trigger.Children(func() {
		icon(c, iconBranch, 12, t.TextMuted)
		ui.Text(c, "Branches").FontSize(11.5).TextColor(t.TextMuted)
		icon(c, iconChevronDown, 11, t.TextMuted)
	})
	if trigger.Clicked() {
		a.branchesOpen = !a.branchesOpen
	}
	ui.PopoverBase(c, trigger, &a.branchesOpen, func(panel ui.Element) {
		panel.AttachTo(trigger, ui.AnchorBottomEnd, ui.AnchorTopEnd).Margin(6, 0, 0, 0).Width(360).Padding(5).Radius(12).Background(t.Background).Border(1, t.Border).Shadow(0, 10, 32, 0, ui.RGBA(0, 0, 0, 0.14))
		ui.Column(c).FillWidth().Children(func() {
			ui.Row(c).Height(25).Padding(0, 4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "SESSION TREE").FontSize(10).Bold().TextColor(t.TextMuted).Grow(1)
				if chat.BranchBusy {
					ui.Spinner(c).Size(10, 10)
				}
			})
			if chat.BranchError != "" {
				ui.Text(c, chat.BranchError).FontSize(11).TextColor(t.Danger).Padding(0, 4, 6, 4)
			}
			if locked := chat.Running || chat.Loading || chat.BranchBusy; locked && pi.HasBranches(chat.BranchTree) {
				ui.Text(c, "Finish the current turn to switch branches.").FontSize(10.5).TextColor(t.TextMuted).Padding(0, 4, 6, 4)
			}
			if len(chat.BranchTree) == 0 {
				ui.Text(c, "No branches yet").FontSize(12).TextColor(t.TextMuted).Padding(8, 4)
				return
			}
			activePath := branchPathIDs(chat.BranchTree, chat.BranchLeafID)
			var rows []branchRow
			for _, node := range pi.BranchLeaves(chat.BranchTree) {
				rows = appendBranchRows(rows, node, 0, nil, true)
			}
			ui.Scroll(c).MaxHeight(330).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Children(func() {
					for _, row := range rows {
						a.branchTreeRow(c, chat, row, activePath)
					}
				})
			})
		})
	})
}

func appendBranchRows(rows []branchRow, node *pi.BranchNode, depth int, parentLines []bool, last bool) []branchRow {
	if node == nil {
		return rows
	}
	if node.Preview == "" && node.Entry.Role == "" {
		for i, child := range node.Children {
			rows = appendBranchRows(rows, child, depth, appendLine(parentLines, !last), i == len(node.Children)-1)
		}
		return rows
	}
	rows = append(rows, branchRow{node: node, depth: depth, parentLines: parentLines, last: last})
	for i, child := range node.Children {
		rows = appendBranchRows(rows, child, depth+1, appendLine(parentLines, !last), i == len(node.Children)-1)
	}
	return rows
}

func appendLine(lines []bool, value bool) []bool {
	result := make([]bool, len(lines), len(lines)+1)
	copy(result, lines)
	return append(result, value)
}

func branchPathIDs(nodes []*pi.BranchNode, target string) map[string]bool {
	result := map[string]bool{}
	if target == "" {
		return result
	}
	type pathNode struct {
		node *pi.BranchNode
		path []string
	}
	stack := make([]pathNode, 0, len(nodes))
	for _, node := range nodes {
		stack = append(stack, pathNode{node: node, path: []string{node.Entry.ID}})
	}
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if current.node.Entry.ID == target || containsString(current.node.CompressedEntryIDs, target) {
			for _, id := range current.path {
				result[id] = true
			}
			return result
		}
		for _, child := range current.node.Children {
			path := append(append([]string(nil), current.path...), child.Entry.ID)
			stack = append(stack, pathNode{node: child, path: path})
		}
	}
	return result
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func (a *app) branchTreeRow(c *ui.Context, chat *chatState, row branchRow, activePath map[string]bool) {
	t := c.Theme()
	node := row.node
	selected := node.Entry.ID == chat.BranchLeafID || containsString(node.CompressedEntryIDs, chat.BranchLeafID)
	onPath := len(activePath) == 0 || activePath[node.Entry.ID]
	locked := chat.Running || chat.Loading || chat.BranchBusy
	label := node.Preview
	if label == "" {
		label = strings.ReplaceAll(node.Entry.Type, "_", " ")
	}
	label = oneLine(label, 80)
	textColor := t.Text
	fontWeight := 500
	if !onPath {
		textColor = textColor.Alpha(0.55)
		fontWeight = 400
	}
	button := ui.ButtonBase(c.Key("branch-"+node.Entry.ID)).Label("Switch to branch "+label).MinHeight(28).Padding(0, 5, 0, 0).Radius(6).Justify(ui.Start).AlignItems(ui.Center).Gap(5).Disabled(locked)
	hoverBackground(c, button)
	button.Children(func() {
		a.branchGuides(c, row)
		dotColor := t.TextMuted
		if !onPath {
			dotColor = t.TextMuted.Alpha(0.5)
		}
		if selected {
			ui.Box(c).Size(7, 7).Radius(4).Background(t.Text)
		} else {
			ui.Box(c).Size(7, 7).Radius(4).Border(1, dotColor)
		}
		if skipped := len(node.CompressedEntryIDs); skipped > 0 {
			ui.Text(c, fmt.Sprintf("+%d", skipped)).FontSize(10).TextColor(t.TextMuted)
		}
		ui.Text(c, label).FontSize(11.5).FontWeight(fontWeight).TextColor(textColor).SingleLine().Grow(1).MinWidth(0)
		if selected {
			icon(c, iconCheck, 11, t.Text)
		}
	})
	if button.Clicked() && !locked {
		a.branchesOpen = false
		a.chooseBranch(node.Entry.ID)
	}
}

func (a *app) branchGuides(c *ui.Context, row branchRow) {
	t := c.Theme()
	ui.Row(c).Height(28).AlignItems(ui.Stretch).Children(func() {
		for _, line := range row.parentLines {
			guide := ui.Row(c).Width(13).FillHeight().Justify(ui.Center)
			if line {
				guide.Children(func() { ui.Box(c).Width(1).FillHeight().Background(t.Border) })
			}
		}
		ui.Box(c).Width(14).FillHeight().Draw(func(p *ui.Painter, r ui.Rect) {
			cx := r.X + 6
			bottom := r.Y + r.H
			if row.last {
				bottom = r.Y + r.H/2
			}
			p.Line(cx, r.Y, cx, bottom, 1, t.Border)
			p.Line(cx, r.Y+r.H/2, cx+8, r.Y+r.H/2, 1, t.Border)
		})
	})
}
