// Package banner builds the server's lines for the shared startup renderer.
package banner

import (
	"os"
	"strings"

	commonbanner "github.com/apimgr/airports/src/common/banner"
	"github.com/apimgr/airports/src/common/display"
	"github.com/apimgr/airports/src/common/i18n"
	"github.com/apimgr/airports/src/common/terminal"
)

type ServerBannerInfo struct {
	AppName         string
	Version         string
	AppMode         string
	StartupDatetime string
	URLs            []string
	OnionURL        string
	I2PURL          string
	AdminToken      string
	ForceColor      *bool
	ConfigColor     *bool
	ConfigEmoji     *bool
	Lang            string
}

func bannerGroups(info ServerBannerInfo) [][]commonbanner.Line {
	translate := func(key string) string {
		value := i18n.TranslateText(info.Lang, key)
		if value == key {
			return keyFallback(key)
		}
		return value
	}
	iconLine := func(icon, text string) commonbanner.Line {
		return commonbanner.Line{Icon: icon, Plain: text}
	}
	modeIcon := "🔒"
	if strings.HasPrefix(info.AppMode, "development") {
		modeIcon = "🔧"
	}
	groups := [][]commonbanner.Line{
		{{Plain: info.AppName + " · " + info.Version, Fancy: "🚀 " + info.AppName + " · 📦 " + info.Version}},
		{iconLine(modeIcon, translate("cli.running_in_mode_label")+": "+info.AppMode)},
	}
	var overlays []commonbanner.Line
	for _, overlay := range []struct{ icon, key, value string }{
		{"🧅", "cli.banner_onion_label", info.OnionURL},
		{"🔗", "cli.banner_i2p_label", info.I2PURL},
	} {
		if overlay.value != "" {
			overlays = append(overlays, iconLine(overlay.icon, translate(overlay.key)+": "+overlay.value))
		}
	}
	if len(overlays) > 0 {
		groups = append(groups, overlays)
	}
	listening := make([]commonbanner.Line, 0, len(info.URLs))
	for _, address := range info.URLs {
		listening = append(listening, iconLine("📡", translate("cli.banner_listening_label")+" "+address))
	}
	listening = append(listening, iconLine("✅", translate("cli.banner_started_label")+" "+info.StartupDatetime))
	return append(groups, listening)
}

func keyFallback(key string) string {
	switch key {
	case "cli.running_in_mode_label":
		return "Running in mode"
	case "cli.banner_onion_label":
		return "Tor"
	case "cli.banner_i2p_label":
		return "I2P"
	case "cli.banner_smtp_label":
		return "SMTP"
	case "cli.banner_listening_label":
		return "Listening on"
	case "cli.banner_started_label":
		return "Server started on"
	case "cli.banner_admin_token_label":
		return "Admin token (shown once)"
	default:
		return key
	}
}

func makeBanner(info ServerBannerInfo) commonbanner.Banner {
	if info.AppName == "" {
		info.AppName = "airports"
	}
	if info.Version == "" {
		info.Version = "unknown"
	}
	micro := info.AppName
	if len(info.URLs) > 0 {
		micro += " " + info.URLs[0]
	}
	var after []string
	if info.AdminToken != "" {
		after = append(after, keyFallbackIfMissing(info.Lang, "cli.banner_admin_token_label")+": "+info.AdminToken)
	}
	return commonbanner.Banner{
		Groups: bannerGroups(info), Micro: micro, After: after,
		ForceColor: info.ForceColor, ConfigColor: info.ConfigColor, ConfigEmoji: info.ConfigEmoji,
	}
}

func keyFallbackIfMissing(lang, key string) string {
	value := i18n.TranslateText(lang, key)
	if value == key {
		return keyFallback(key)
	}
	return value
}

func RenderServerStartupBanner(info ServerBannerInfo) string {
	return commonbanner.Render(makeBanner(info))
}

func renderServerStartupBanner(info ServerBannerInfo, size terminal.TerminalSize, env display.DisplayEnv) string {
	return commonbanner.RenderFor(makeBanner(info), size, env, os.Getenv("NO_COLOR"))
}

func PrintServerStartupBanner(info ServerBannerInfo) {
	commonbanner.Print(makeBanner(info))
}
