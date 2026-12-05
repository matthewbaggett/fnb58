package main

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
)

// Palette: a deep neutral background and one accent colour.
var (
	colBG      = color.NRGBA{0x0b, 0x0d, 0x12, 0xff}
	colSurface = color.NRGBA{0x13, 0x17, 0x20, 0xff}
	colRaised  = color.NRGBA{0x1a, 0x1f, 0x2b, 0xff}
	colBorder  = color.NRGBA{0x25, 0x2c, 0x3b, 0xff}
	colGrid    = color.NRGBA{0xff, 0xff, 0xff, 0x0f}
	colText    = color.NRGBA{0xe6, 0xe9, 0xf0, 0xff}
	colMuted   = color.NRGBA{0x7d, 0x87, 0x99, 0xff}
	colAccent  = color.NRGBA{0x3d, 0xd6, 0xc6, 0xff}
	colWarn    = color.NRGBA{0xe8, 0x9a, 0x4a, 0xff}
)

type darkTheme struct{}

var _ fyne.Theme = darkTheme{}

func (darkTheme) Color(n fyne.ThemeColorName, _ fyne.ThemeVariant) color.Color {
	switch n {
	case theme.ColorNameBackground:
		return colBG
	case theme.ColorNameForeground:
		return colText
	case theme.ColorNameDisabled, theme.ColorNamePlaceHolder:
		return colMuted
	case theme.ColorNameButton, theme.ColorNameInputBackground, theme.ColorNameMenuBackground, theme.ColorNameOverlayBackground:
		return colSurface
	case theme.ColorNamePrimary, theme.ColorNameFocus, theme.ColorNameHyperlink:
		return colAccent
	case theme.ColorNameSelection:
		return color.NRGBA{0x3d, 0xd6, 0xc6, 0x30}
	case theme.ColorNameHover:
		return color.NRGBA{0xff, 0xff, 0xff, 0x0c}
	case theme.ColorNamePressed:
		return color.NRGBA{0xff, 0xff, 0xff, 0x18}
	case theme.ColorNameSeparator, theme.ColorNameInputBorder, theme.ColorNameShadow:
		return colBorder
	case theme.ColorNameForegroundOnPrimary:
		return colBG
	case theme.ColorNameError:
		return colWarn
	}
	return theme.DefaultTheme().Color(n, theme.VariantDark)
}

func (darkTheme) Font(s fyne.TextStyle) fyne.Resource { return theme.DefaultTheme().Font(s) }
func (darkTheme) Icon(n fyne.ThemeIconName) fyne.Resource {
	return theme.DefaultTheme().Icon(n)
}

func (darkTheme) Size(n fyne.ThemeSizeName) float32 {
	switch n {
	case theme.SizeNamePadding:
		return 8
	case theme.SizeNameInnerPadding:
		return 10
	case theme.SizeNameText:
		return 13
	case theme.SizeNameInputRadius, theme.SizeNameSelectionRadius:
		return 8
	}
	return theme.DefaultTheme().Size(n)
}
