package server

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apimgr/airports/src/config"
)

func TestRuntimeCSSUsesContrastAdjustedThemeColors(t *testing.T) {
	base, ok := parseAccentColor("#777777")
	if !ok {
		t.Fatal("parseAccentColor() rejected valid color")
	}
	darkBackground := accentColor{r: 40, g: 42, b: 54}
	lightBackground := accentColor{r: 255, g: 255, b: 255}
	dark := accentForBackground(base, darkBackground, true)
	light := accentForBackground(base, lightBackground, false)
	if accentContrast(dark, darkBackground) < 4.5 {
		t.Errorf("dark theme contrast = %.2f, want at least 4.5", accentContrast(dark, darkBackground))
	}
	if accentContrast(light, lightBackground) < 4.5 {
		t.Errorf("light theme contrast = %.2f, want at least 4.5", accentContrast(light, lightBackground))
	}

	server := &Server{config: config.DefaultApplicationConfig()}
	server.config.Web.UI.Accent = "#777777"
	response := httptest.NewRecorder()
	server.handleRuntimeCSS(response, httptest.NewRequest("GET", "/static/css/runtime.css", nil))
	if response.Code != 200 || !strings.Contains(response.Body.String(), "@layer tokens") || !strings.Contains(response.Body.String(), "html.theme-light") || !strings.Contains(response.Body.String(), "prefers-color-scheme: light") {
		t.Fatalf("runtime CSS response = (%d, %s)", response.Code, response.Body.String())
	}
	if response.Header().Get("ETag") == "" || runtimeCSSVersion(server.config) == "" {
		t.Fatal("runtime CSS response or template version omitted its configuration hash")
	}
}

func TestRuntimeCSSIsEmittedOnlyForConfiguredTokens(t *testing.T) {
	cfg := config.DefaultApplicationConfig()
	if _, ok := runtimeCSSContent(cfg); ok {
		t.Fatal("runtime CSS was generated with default settings")
	}
	cfg.Server.Notifications.WebUI.WarningDuration = 8
	css, ok := runtimeCSSContent(cfg)
	if !ok || !strings.Contains(css, "--toast-duration-warning: 8s") || strings.Contains(css, "--toast-duration:") || strings.Contains(css, "--color-primary:") {
		t.Fatalf("warning-only runtime CSS = (%t, %q)", ok, css)
	}
	cfg.Server.Notifications.WebUI.Duration = 0
	cfg.Web.UI.Accent = "#777777"
	css, ok = runtimeCSSContent(cfg)
	if !ok || !strings.Contains(css, "--toast-duration: 0s") || !strings.Contains(css, "--toast-duration-warning: 8s") || !strings.Contains(css, "--color-primary:") {
		t.Fatalf("combined runtime CSS = (%t, %q)", ok, css)
	}
}

func TestRuntimeCSSHandlerReturnsNotFoundWhenNoTokensNeedOverrides(t *testing.T) {
	server := &Server{config: config.DefaultApplicationConfig()}
	response := httptest.NewRecorder()
	server.handleRuntimeCSS(response, httptest.NewRequest("GET", "/static/css/runtime.css", nil))
	if response.Code != 404 {
		t.Fatalf("runtime CSS status = %d, want 404", response.Code)
	}
}

func TestRenderedPageLinksVersionedRuntimeCSSAndToastDurations(t *testing.T) {
	server := newTestServer(t)
	server.config.Web.UI.Accent = "#777777"
	server.config.Server.Notifications.WebUI.Duration = 7
	server.config.Server.Notifications.WebUI.WarningDuration = 9
	request := httptest.NewRequest("GET", "/", nil)
	request.Header.Set("User-Agent", "Mozilla/5.0")
	request.Header.Set("Accept", "text/html")
	response := httptest.NewRecorder()
	server.renderTemplate(response, request, "home", map[string]interface{}{"Title": "Airport"})
	body := response.Body.String()
	common := strings.Index(body, "/static/css/common.css?v=")
	runtime := strings.Index(body, "/static/css/runtime.css?v="+runtimeCSSVersion(server.config))
	components := strings.Index(body, "/static/css/components.css?v=")
	if common < 0 || runtime <= common || components <= runtime {
		t.Fatalf("runtime stylesheet link order is wrong: common=%d runtime=%d components=%d", common, runtime, components)
	}
	for _, want := range []string{`data-toast-duration="7"`, `data-toast-warning-duration="9"`} {
		if !strings.Contains(body, want) {
			t.Errorf("rendered page omitted %q", want)
		}
	}
}

func TestParseAccentColorRejectsInvalidValues(t *testing.T) {
	for _, value := range []string{"", "#fff", "fff", "#12345g", "##123456", "#12345678"} {
		if _, ok := parseAccentColor(value); ok {
			t.Errorf("parseAccentColor(%q) accepted invalid value", value)
		}
	}
}
