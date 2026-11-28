package app

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

type palette struct {
	sidebar  ui.Color
	field    ui.Color
	inset    ui.Color
	line     ui.Color
	faint    ui.Color
	selected ui.Color
}

func applyTheme(c *ui.Context) palette {
	t := c.Theme()
	if t.Dark {
		t.Background = ui.Hex("#141413")
		t.Surface = ui.Hex("#232322")
		t.SurfaceHover = ui.Hex("#262625")
		t.SurfacePressed = ui.Hex("#2d2d2b")
		t.Border = ui.Hex("#2b2b29")
		t.Text = ui.Hex("#f2f2ef")
		t.TextMuted = ui.Hex("#a3a39f")
		t.Accent = ui.Hex("#f5f5f2")
		t.AccentHover = ui.Hex("#ffffff")
		t.AccentPressed = ui.Hex("#dcdcd8")
		t.AccentText = ui.Hex("#111111")
		t.Danger = ui.Hex("#ff7b72")
		t.Focus = ui.Hex("#5a5a56")
		p := palette{sidebar: ui.Hex("#111110"), field: ui.Hex("#161615"), inset: ui.Hex("#181817"), line: ui.Hex("#262625"), faint: ui.Hex("#6f6f6b"), selected: ui.Hex("#222221")}
		t.Selection = t.Text.Alpha(0.2)
		c.SetTheme(t)
		return p
	}
	t.Background = ui.Hex("#ffffff")
	t.Surface = ui.Hex("#f5f5f3")
	t.SurfaceHover = ui.Hex("#f1f1ef")
	t.SurfacePressed = ui.Hex("#e6e6e3")
	t.Border = ui.Hex("#e6e6e3")
	t.Text = ui.Hex("#171717")
	t.TextMuted = ui.Hex("#6f6f6c")
	t.Accent = ui.Hex("#111111")
	t.AccentHover = ui.Hex("#292929")
	t.AccentPressed = ui.Hex("#3b3b3b")
	t.AccentText = ui.Hex("#ffffff")
	t.Danger = ui.Hex("#b42318")
	t.Focus = ui.Hex("#b8b8b3")
	t.Selection = t.Text.Alpha(0.14)
	c.SetTheme(t)
	return palette{sidebar: ui.Hex("#f7f7f4"), field: ui.Hex("#ffffff"), inset: ui.Hex("#fafaf8"), line: ui.Hex("#ededeb"), faint: ui.Hex("#a3a3a0"), selected: ui.Hex("#ececea")}
}

func (a *app) updateMarkdownTheme(c *ui.Context) {
	t := c.Theme()
	if a.mdTheme != nil && a.mdTheme.Text == t.Text && a.mdTheme.CodeBlockBackground == t.Text.Alpha(0.04) {
		return
	}
	theme := markdown.DefaultTheme(t)
	theme.FontSize = 14
	theme.LineHeight = 1.55
	theme.Link = t.Text
	theme.LinkWeight = 500
	theme.CodeBlockRadius = 9
	a.md.Theme = theme
	a.md.Reveal = &markdown.Reveal{Unit: markdown.AtOnce, Fade: -time.Nanosecond}
	a.mdTheme = theme
}

func hoverBackground(c *ui.Context, element ui.Element) ui.Element {
	if element.Hovered() {
		element.Background(c.Theme().SurfaceHover)
	}
	return element
}

func textButton(c *ui.Context, label string) ui.Element {
	button := ui.ButtonBase(c).Label(label).Height(28).Padding(0, 7).Radius(7).Center().Gap(5)
	hoverBackground(c, button)
	button.AlignSelf(ui.Start).Children(func() {
		ui.Text(c, label).FontSize(11.5).TextColor(c.Theme().TextMuted).SingleLine()
	})
	return button
}
