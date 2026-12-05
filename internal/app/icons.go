package app

import "github.com/egoist/mygo/ui"

type iconName int

const (
	iconPlus iconName = iota
	iconFolder
	iconFolderOpen
	iconChevronDown
	iconChevronRight
	iconArrowUp
	iconStop
	iconCheck
	iconCompose
	iconCopy
	iconBranch
	iconArchive
	iconPanelLeft
	iconSteer
	iconTrash
	iconPaperclip
	iconClose
	iconTerminal
)

const iconStyle = `fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"`

var iconDocuments = [...][]byte{
	iconPlus:         []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path ` + iconStyle + ` d="M12 5v14M5 12h14"/></svg>`),
	iconFolder:       []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path ` + iconStyle + ` d="M3.5 7.5a2 2 0 0 1 2-2h4l2 2h7a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2h-13a2 2 0 0 1-2-2z"/></svg>`),
	iconFolderOpen:   []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path ` + iconStyle + ` d="M6 14l1.5-2.9A2 2 0 0 1 9.24 10H20a2 2 0 0 1 1.94 2.5l-1.54 6a2 2 0 0 1-1.95 1.5H4a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h3.9a2 2 0 0 1 1.69.9l.81 1.2a2 2 0 0 0 1.67.9H18a2 2 0 0 1 2 2v2"/></svg>`),
	iconChevronDown:  []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path ` + iconStyle + ` d="m6 9 6 6 6-6"/></svg>`),
	iconChevronRight: []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path ` + iconStyle + ` d="m9 6 6 6-6 6"/></svg>`),
	iconArrowUp:      []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path ` + iconStyle + ` d="M12 19V5m-6 6 6-6 6 6"/></svg>`),
	iconStop:         []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><rect x="5" y="5" width="14" height="14" rx="2.5" fill="currentColor"/></svg>`),
	iconCheck:        []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path ` + iconStyle + ` d="m5 12.5 4.2 4.2L19 7"/></svg>`),
	iconCompose:      []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path ` + iconStyle + ` d="M4 20h4L18.2 9.8a2.8 2.8 0 0 0-4-4L4 16zM13.5 6.5l4 4"/></svg>`),
	iconCopy:         []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path ` + iconStyle + ` d="M9 9h9a1 1 0 0 1 1 1v9a1 1 0 0 1-1 1H9a1 1 0 0 1-1-1v-9a1 1 0 0 1 1-1zM5 15H4a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h10a1 1 0 0 1 1 1v1"/></svg>`),
	iconBranch:       []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><g ` + iconStyle + `><path d="M6 3v12M18 9a9 9 0 0 1-9 9"/><circle cx="18" cy="6" r="3"/><circle cx="6" cy="18" r="3"/></g></svg>`),
	iconArchive:      []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path ` + iconStyle + ` d="M4 5.5h16v4H4zM5.5 9.5v8a1 1 0 0 0 1 1h11a1 1 0 0 0 1-1v-8M9.5 13h5"/></svg>`),
	iconPanelLeft:    []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path ` + iconStyle + ` d="M4 4.5h16a1.5 1.5 0 0 1 1.5 1.5v12a1.5 1.5 0 0 1-1.5 1.5H4A1.5 1.5 0 0 1 2.5 18V6A1.5 1.5 0 0 1 4 4.5zM9 4.5v15"/></svg>`),
	iconSteer:        []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path ` + iconStyle + ` d="M9.5 5.5 5 10l4.5 4.5M5 10h8.5a5.5 5.5 0 0 1 5.5 5.5v3"/></svg>`),
	iconTrash:        []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path ` + iconStyle + ` d="M4 6.5h16M9.5 6.5V5a1 1 0 0 1 1-1h3a1 1 0 0 1 1 1v1.5M6.5 6.5l.8 12.2a1.5 1.5 0 0 0 1.5 1.3h6.4a1.5 1.5 0 0 0 1.5-1.3l.8-12.2M10.5 10.5v6M13.5 10.5v6"/></svg>`),
	iconPaperclip:    []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path ` + iconStyle + ` d="m20 11-8.2 8.2a5 5 0 0 1-7-7l8.8-8.8a3.5 3.5 0 0 1 5 5l-8.8 8.8a2 2 0 0 1-2.9-2.9L15.6 7"/></svg>`),
	iconClose:        []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path ` + iconStyle + ` d="m7 7 10 10M17 7 7 17"/></svg>`),
	iconTerminal:     []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><g ` + iconStyle + `><rect x="3" y="4.5" width="18" height="15" rx="2"/><path d="m7.5 9.5 3 2.5-3 2.5M13 15h4"/></g></svg>`),
}

var iconSVGs = func() [iconTerminal + 1]*ui.SVG {
	var result [iconTerminal + 1]*ui.SVG
	for name, data := range iconDocuments {
		result[name] = ui.MustParseSVG(data)
	}
	return result
}()

func icon(c *ui.Context, name iconName, size float32, tint ui.Color) ui.Element {
	if name < 0 || int(name) >= len(iconSVGs) {
		return ui.Box(c).Size(size, size)
	}
	return ui.Icon(c, iconSVGs[name]).Size(size, size).TextColor(tint)
}

func glyphButton(c *ui.Context, name iconName, label, tooltip string) ui.Element {
	button := ui.ButtonBase(c).Label(label).Tooltip(tooltip).Size(26, 26).Radius(6).Center()
	hoverBackground(c, button)
	button.Children(func() { icon(c, name, 15, c.Theme().TextMuted) })
	return button
}

func smallGlyphButton(c *ui.Context, name iconName, label, tooltip string) ui.Element {
	button := ui.ButtonBase(c).Label(label).Tooltip(tooltip).Size(16, 16).Radius(4).Center()
	hoverBackground(c, button)
	button.Children(func() { icon(c, name, 10, c.Theme().TextMuted) })
	return button
}
