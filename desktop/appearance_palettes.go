package main

import "github.com/egoist/mygo/ui"

// Fixed local palettes match the Android client. Existing system/light/dark
// preferences retain their original soft colors and terminal settings.
type interfacePalette struct {
	id, label                                                                                  string
	dark                                                                                       bool
	background, panel, raised, ink, muted, accent, onAccent, border, selected, warning, danger string
}

var interfacePalettes = []interfacePalette{
	{"mint", "薄荷深色", true, "#181d22", "#20262d", "#29313a", "#edf1f5", "#a3aebc", "#7ee0c6", "#0d2922", "#35404b", "#243b35", "#f0c27b", "#fca5a5"},
	{"midnight", "午夜蓝 · 深色", true, "#141c2b", "#1c273b", "#25344f", "#e8effa", "#abbbd4", "#9cc7ff", "#102542", "#394d6b", "#243b58", "#f1c68e", "#ffb4ab"},
	{"plum", "石墨紫 · 深色", true, "#1c1924", "#252130", "#302b3e", "#f1ebf7", "#bbb0ca", "#d4b7f5", "#2d1947", "#483f56", "#3a2f4a", "#efc58e", "#ffb2bb"},
	{"cloud", "云白蓝 · 浅色", false, "#ffffff", "#f5f7fb", "#e9eff7", "#152232", "#4b5e73", "#19569f", "#ffffff", "#d8e1ec", "#dceafc", "#8c5308", "#b42b33"},
	{"paper", "暖纸棕 · 浅色", false, "#fcfaf6", "#f5f0e7", "#ece4d7", "#2b241b", "#5d5041", "#775026", "#ffffff", "#dfd5c6", "#e8ddcc", "#7d4f0a", "#a83432"},
	{"porcelain", "晴瓷白 · 浅色", false, "#ffffff", "#f5f7f9", "#ebf0f4", "#111827", "#4b5563", "#0d6e66", "#ffffff", "#dfe5ec", "#dff2ee", "#9a4a06", "#b91c1c"},
}

func findInterfacePalette(id string) (interfacePalette, bool) {
	for _, p := range interfacePalettes {
		if p.id == id {
			return p, true
		}
	}
	return interfacePalette{}, false
}

func (p interfacePalette) apply(t *ui.Theme) {
	t.Dark = p.dark
	t.Background = ui.Hex(p.background)
	t.Surface = ui.Hex(p.panel)
	t.SurfaceHover = ui.Hex(p.raised)
	t.SurfacePressed = ui.Hex(p.selected)
	t.Text = ui.Hex(p.ink)
	t.TextMuted = ui.Hex(p.muted)
	t.Border = ui.Hex(p.border)
	t.Accent = ui.Hex(p.accent)
	t.AccentText = ui.Hex(p.onAccent)
	t.AccentHover = t.Accent.Mix(t.AccentText, .06)
	t.AccentPressed = t.Accent.Mix(t.AccentText, .12)
	t.Selection = ui.Hex(p.selected)
	t.Focus = t.Accent
	t.Danger = ui.Hex(p.danger)
	t.Warning = ui.Hex(p.warning)
	t.Success = t.Accent
	t.Scrollbar = t.Border
	t.Inverse, t.InverseText = t.Text, t.Background
}
