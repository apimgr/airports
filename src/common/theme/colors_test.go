package theme

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestThemePaletteMatchesAuthoritativeWebCSS(t *testing.T) {
	cssPath := filepath.Join("..", "..", "server", "static", "css", "common.css")
	css, err := os.ReadFile(cssPath)
	if err != nil {
		t.Fatalf("read authoritative web palette %s: %v", cssPath, err)
	}
	dark := cssCustomProperties(t, string(css), ":root")
	light := cssCustomProperties(t, string(css), "html.theme-light")
	roles := []struct {
		property string
		dark     string
		light    string
	}{
		{property: "--color-bg", dark: ThemePaletteDark.Background, light: ThemePaletteLight.Background},
		{property: "--color-text", dark: ThemePaletteDark.Foreground, light: ThemePaletteLight.Foreground},
		{property: "--color-primary", dark: ThemePaletteDark.Primary, light: ThemePaletteLight.Primary},
		{property: "--color-secondary", dark: ThemePaletteDark.Secondary, light: ThemePaletteLight.Secondary},
		{property: "--color-accent", dark: ThemePaletteDark.Accent, light: ThemePaletteLight.Accent},
		{property: "--color-success", dark: ThemePaletteDark.Success, light: ThemePaletteLight.Success},
		{property: "--color-warning", dark: ThemePaletteDark.Warning, light: ThemePaletteLight.Warning},
		{property: "--color-error", dark: ThemePaletteDark.Error, light: ThemePaletteLight.Error},
		{property: "--color-info", dark: ThemePaletteDark.Info, light: ThemePaletteLight.Info},
		{property: "--color-muted", dark: ThemePaletteDark.Muted, light: ThemePaletteLight.Muted},
		{property: "--color-border", dark: ThemePaletteDark.Border, light: ThemePaletteLight.Border},
	}
	for _, role := range roles {
		if got := dark[role.property]; got != role.dark {
			t.Errorf("dark common.css %s = %q, ThemePaletteDark = %q", role.property, got, role.dark)
		}
		if got := light[role.property]; got != role.light {
			t.Errorf("light common.css %s = %q, ThemePaletteLight = %q", role.property, got, role.light)
		}
	}
}

func cssCustomProperties(t *testing.T, css, selector string) map[string]string {
	t.Helper()
	blockPattern := regexp.MustCompile(`(?ms)^` + regexp.QuoteMeta(selector) + `\s*\{([^}]*)\}`)
	match := blockPattern.FindStringSubmatch(css)
	if len(match) != 2 {
		t.Fatalf("CSS selector %q not found", selector)
	}
	propertyPattern := regexp.MustCompile(`(?m)^\s*(--[a-z0-9-]+)\s*:\s*([^;]+);`)
	properties := make(map[string]string)
	for _, property := range propertyPattern.FindAllStringSubmatch(match[1], -1) {
		properties[property[1]] = strings.TrimSpace(property[2])
	}
	return properties
}
