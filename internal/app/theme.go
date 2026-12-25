package app

import (
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// palette is one appearance's colors, for the whole window: its surfaces and
// ink, and the glass of 引力场's search field, the dock, pills and cards.
type palette struct {
	dark                bool
	bgHex               string // the window's, shown as it resizes
	bg, raised, popover ui.Color
	well                ui.Color // where a cover shows once loaded
	text, muted, faint  ui.Color
	strong              ui.Color // ink marking what is chosen
	hairline            ui.Color
	hover, press        ui.Color
	accent              ui.Color
	danger              ui.Color // error text (pal.accent doubles as it in a few mode UIs)
	veil                []ui.GradientStop // 引力场's backdrop

	searchTint, searchFocus, searchBorder, focusBorder, searchInset, searchShadow ui.Color
	dockTint, dockBorder, dockInset, dockShadow, dockActiveBg, dockHoverBg        ui.Color
	pillBg, pillHoverBg, pillBorder                                               ui.Color
	tabActiveBg, tabActiveBd, tabHoverBg                                          ui.Color
	cardBorder, cardHoverBd, cardShadow                                           ui.Color
	popoverBd, popoverHover                                                       ui.Color
}

var (
	lightPal = palette{
		bgHex:    "#f5f7fb",
		bg:       ui.Hex("#f5f7fb"),
		raised:   ui.RGBA(255, 255, 255, 0.86),
		popover:  ui.RGBA(250, 252, 255, 0.86),
		well:     ui.Hex("#e4e7ee"),
		text:     ui.RGBA(17, 20, 30, 0.92),
		muted:    ui.RGBA(17, 20, 30, 0.56),
		faint:    ui.RGBA(17, 20, 30, 0.38),
		strong:   ui.Hex("#11141e"),
		hairline: ui.RGBA(15, 23, 42, 0.10),
		hover:    ui.RGBA(15, 23, 42, 0.055),
		press:    ui.RGBA(15, 23, 42, 0.09),
		accent:   ui.Hex("#fe2c55"),
		danger:   ui.Hex("#d92d20"),
		// Porcelain: brightest at the center, cooling toward the edges.
		veil: []ui.GradientStop{
			{Color: ui.Hex("#ffffff"), At: 0},
			{Color: ui.Hex("#f9fbff"), At: 0.32},
			{Color: ui.Hex("#f0f3fa"), At: 0.68},
			{Color: ui.Hex("#e6eaf4"), At: 1},
		},
		searchTint:   ui.RGBA(255, 255, 255, 0.80),
		searchFocus:  ui.RGBA(255, 255, 255, 0.94),
		searchBorder: ui.RGBA(15, 23, 42, 0.13),
		focusBorder:  ui.RGBA(15, 23, 42, 0.28),
		searchInset:  ui.RGBA(255, 255, 255, 0.96),
		searchShadow: ui.RGBA(15, 23, 42, 0.14),
		dockTint:     ui.RGBA(252, 253, 255, 0.80),
		dockBorder:   ui.RGBA(255, 255, 255, 0.82),
		dockInset:    ui.RGBA(255, 255, 255, 0.98),
		dockShadow:   ui.RGBA(15, 23, 42, 0.13),
		dockActiveBg: ui.RGBA(15, 23, 42, 0.09),
		dockHoverBg:  ui.RGBA(15, 23, 42, 0.055),
		pillBg:       ui.RGBA(255, 255, 255, 0.76),
		pillHoverBg:  ui.RGBA(255, 255, 255, 0.94),
		pillBorder:   ui.RGBA(15, 23, 42, 0.11),
		tabActiveBg:  ui.RGBA(255, 255, 255, 0.92),
		tabActiveBd:  ui.RGBA(15, 23, 42, 0.14),
		tabHoverBg:   ui.RGBA(15, 23, 42, 0.055),
		cardBorder:   ui.RGBA(15, 23, 42, 0.11),
		cardHoverBd:  ui.RGBA(15, 23, 42, 0.28),
		cardShadow:   ui.RGBA(15, 23, 42, 0.20),
		popoverBd:    ui.RGBA(15, 23, 42, 0.14),
		popoverHover: ui.RGBA(15, 23, 42, 0.055),
	}

	darkPal = palette{
		dark:     true,
		bgHex:    "#000000",
		bg:       ui.Hex("#000000"),
		raised:   ui.RGBA(18, 21, 32, 0.82),
		popover:  ui.RGBA(20, 23, 36, 0.84),
		well:     ui.Hex("#14161e"),
		text:     ui.RGBA(255, 255, 255, 0.96),
		muted:    ui.RGBA(255, 255, 255, 0.62),
		faint:    ui.RGBA(255, 255, 255, 0.38),
		strong:   white,
		hairline: ui.RGBA(255, 255, 255, 0.11),
		hover:    ui.RGBA(255, 255, 255, 0.075),
		press:    ui.RGBA(255, 255, 255, 0.12),
		accent:   ui.Hex("#fe2c55"),
		danger:   ui.Hex("#ff453a"),
		// Deep cosmic obsidian with a luminous radial halo around the search core.
		veil: []ui.GradientStop{
			{Color: ui.Hex("#04050a"), At: 0},
			{Color: ui.Hex("#060811"), At: 0.20},
			{Color: ui.RGBA(112, 142, 228, 0.115), At: 0.36},
			{Color: ui.RGBA(46, 58, 102, 0.06), At: 0.58},
			{Color: ui.Hex("#000000"), At: 0.88},
			{Color: ui.Hex("#000000"), At: 1},
		},
		searchTint:   ui.RGBA(18, 21, 34, 0.72),
		searchFocus:  ui.RGBA(24, 29, 46, 0.86),
		searchBorder: ui.RGBA(255, 255, 255, 0.22),
		focusBorder:  ui.RGBA(255, 255, 255, 0.44),
		searchInset:  ui.RGBA(255, 255, 255, 0.24),
		searchShadow: ui.RGBA(110, 148, 248, 0.24),
		dockTint:     ui.RGBA(20, 23, 35, 0.72),
		dockBorder:   ui.RGBA(255, 255, 255, 0.18),
		dockInset:    ui.RGBA(255, 255, 255, 0.22),
		dockShadow:   ui.RGBA(0, 0, 0, 0.85),
		dockActiveBg: ui.RGBA(255, 255, 255, 0.16),
		dockHoverBg:  ui.RGBA(255, 255, 255, 0.09),
		pillBg:       ui.RGBA(255, 255, 255, 0.08),
		pillHoverBg:  ui.RGBA(255, 255, 255, 0.15),
		pillBorder:   ui.RGBA(255, 255, 255, 0.17),
		tabActiveBg:  ui.RGBA(255, 255, 255, 0.17),
		tabActiveBd:  ui.RGBA(255, 255, 255, 0.30),
		tabHoverBg:   ui.RGBA(255, 255, 255, 0.09),
		cardBorder:   ui.RGBA(255, 255, 255, 0.16),
		cardHoverBd:  ui.RGBA(255, 255, 255, 0.46),
		cardShadow:   ui.RGBA(0, 0, 0, 0.82),
		popoverBd:    ui.RGBA(255, 255, 255, 0.22),
		popoverHover: ui.RGBA(255, 255, 255, 0.10),
	}
)

var (
	douyinAccent        = ui.Hex("#fe2c55")
	hongguoAccent       = ui.Hex("#ff4d3d")
	biliAccent          = ui.Hex("#fb7299")
	youtubeAccent       = ui.Hex("#ff0033")
	renrenAccent        = ui.Hex("#0a84ff")
	tvboxAccent         = ui.Hex("#7c5cff")
	fanqieAccent        = ui.Hex("#fa541c")
	liveAccent          = ui.Hex("#10b981")
	ximalayaAccent      = ui.Hex("#f86442")
	defaultPluginAccent = ui.Hex("#6366f1")
)

func parsePluginAccent(raw string) ui.Color {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	switch len(s) {
	case 3:
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	case 6:
	default:
		return defaultPluginAccent
	}
	for i := range len(s) {
		ch := s[i]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')) {
			return defaultPluginAccent
		}
	}
	return ui.Hex("#" + s)
}

// pageWash is the subtle gradient backdrop for plugin feed pages.
func pageWash() ui.LinearGradient {
	return ui.LinearGradient{
		From:  onOff(pal.dark, ui.Hex("#111726"), ui.Hex("#DFEAFB")),
		To:    onOff(pal.dark, ui.Hex("#0B0A12"), ui.Hex("#F2EDF8")),
		Angle: 150,
	}
}

// paletteFor returns the window palette for the given appearance and app mode
// without mutating lightPal or darkPal. Every mode shares one ground (pure
// black when dark), so switching modes never shifts it; each has its own
// accent only.
func paletteFor(dark bool, mode appMode) palette {
	p := onOff(dark, darkPal, lightPal)
	if mode.isPlugin() {
		if m, ok := knownPluginManifest(mode.pluginID()); ok {
			p.accent = parsePluginAccent(m.EffectiveAccent())
		} else {
			p.accent = defaultPluginAccent
		}
		return p
	}
	switch mode {
	case modeHongguo:
		p.accent = hongguoAccent
	case modeBili:
		p.accent = biliAccent
	case modeYouTube:
		p.accent = youtubeAccent
	case modeRenren:
		p.accent = renrenAccent
	case modeTVBox:
		p.accent = tvboxAccent
	case modeFanqie:
		p.accent = fanqieAccent
	case modeLive:
		p.accent = liveAccent
	case modeXimalaya:
		p.accent = ximalayaAccent
	default:
		p.accent = douyinAccent
	}
	return p
}

func (a *app) paletteFor(dark bool, mode appMode) palette {
	if mode.isPlugin() {
		p := onOff(dark, darkPal, lightPal)
		id := a.resolvePluginID(mode)
		if m, ok := a.lookupPluginManifest(id); ok {
			p.accent = parsePluginAccent(m.EffectiveAccent())
		} else {
			p.accent = defaultPluginAccent
		}
		return p
	}
	return paletteFor(dark, mode)
}

// normalizePluginTheme normalizes a per-plugin theme override to "light",
// "dark", or "" (follow global theme).
func normalizePluginTheme(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "light":
		return "light"
	case "dark":
		return "dark"
	default:
		return ""
	}
}

func normalizePluginThemes(in map[string]string) map[string]string {
	var out map[string]string
	for id, raw := range in {
		id = strings.TrimSpace(id)
		v := normalizePluginTheme(raw)
		if id == "" || v == "" {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[id] = v
	}
	return out
}

func (a *app) pluginTheme(id string) string {
	if a == nil {
		return ""
	}
	return normalizePluginTheme(a.pluginThemes[strings.TrimSpace(id)])
}

func (a *app) setPluginTheme(id, theme string) {
	if a == nil {
		return
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	norm := normalizePluginTheme(theme)
	if norm == "" {
		delete(a.pluginThemes, id)
	} else {
		if a.pluginThemes == nil {
			a.pluginThemes = map[string]string{}
		}
		a.pluginThemes[id] = norm
	}
	if a.mode.isPlugin() && a.resolvePluginID(a.mode) == id {
		a.applyThemeSource()
		a.redraw()
	}
	a.saveSettings()
}

func (a *app) effectiveThemeFor(mode appMode) string {
	if a == nil {
		return ""
	}
	if mode.isPlugin() {
		if id := a.resolvePluginID(mode); id != "" {
			if override := a.pluginTheme(id); override != "" {
				return override
			}
		}
	}
	return a.orbit.theme
}

func (a *app) isDarkFor(mode appMode) bool {
	switch a.effectiveThemeFor(mode) {
	case "dark":
		return true
	case "light":
		return false
	default:
		if a == nil || a.win == nil {
			return false
		}
		return mygo.Theme.IsDark()
	}
}

func (a *app) effectiveIsDark() bool {
	return a.isDarkFor(a.mode)
}

// orbitIsDark reports whether the window is dark: as chosen, or as the system is.
func (a *app) orbitIsDark() bool {
	switch a.orbit.theme {
	case "dark":
		return true
	case "light":
		return false
	default:
		if a.win == nil {
			return false
		}
		return mygo.Theme.IsDark()
	}
}

func (a *app) effectiveThemeSource() mygo.ThemeSource {
	switch a.effectiveThemeFor(a.mode) {
	case "dark":
		return mygo.ThemeDark
	case "light":
		return mygo.ThemeLight
	default:
		return mygo.ThemeSystem
	}
}

const linuxGTKTitlebarButtonCSS = `headerbar.mygo-window-controls button.titlebutton,
headerbar.mygo-window-controls button.titlebutton:hover,
headerbar.mygo-window-controls button.titlebutton:active {
	background-size: 18px 18px;
	background-repeat: no-repeat;
	background-position: center;
}`

var (
	applyNativeThemeSource = func(src mygo.ThemeSource) { mygo.Theme.SetSource(src) }
	applyNativeGTKCSS      = func(css string) error { return nil }
)

// applyThemeSource has the native parts (menus, scroll bars) follow the choice.
func (a *app) applyThemeSource() {
	if a.win == nil {
		return
	}
	src := a.effectiveThemeSource()
	applyNativeThemeSource(src)
	_ = applyNativeGTKCSS(linuxGTKTitlebarButtonCSS)
	a.appliedThemeSource = src
	a.appliedThemeSourceSet = true
}

func (a *app) syncThemeSource() {
	if a.win == nil {
		return
	}
	if !a.appliedThemeSourceSet || a.appliedThemeSource != a.effectiveThemeSource() {
		a.applyThemeSource()
	}
}

func (a *app) toggleOrbitTheme() {
	a.orbit.theme = onOff(a.orbitIsDark(), "light", "dark")
	a.applyThemeSource()
}

func (a *app) toggleEffectiveTheme() {
	if a.mode.isPlugin() {
		if id := a.resolvePluginID(a.mode); id != "" && a.pluginTheme(id) != "" {
			a.setPluginTheme(id, onOff(a.effectiveIsDark(), "light", "dark"))
			return
		}
	}
	a.toggleOrbitTheme()
}
