package banner

import (
	"strings"
	"testing"

	"github.com/apimgr/airports/src/common/display"
	"github.com/apimgr/airports/src/common/terminal"
)

func TestServerBannerLayouts(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	emoji := true
	info := ServerBannerInfo{
		AppName: "airports", Version: "1.2.3", AppMode: "development [debugging]",
		StartupDatetime: "December 4, 2026 at 18:19:15 EST",
		URLs:            []string{"https://airports.example:8443"},
		OnionURL:        "http://airports.onion", I2PURL: "http://airports.b32.i2p",
		AdminToken: "adm_example-token", ConfigEmoji: &emoji, Lang: "en",
	}
	tests := []struct {
		name   string
		width  int
		env    display.DisplayEnv
		checks []string
		absent []string
	}{
		{name: "plain non tty", width: 120, env: display.DisplayEnv{TerminalType: "xterm-256color"}, checks: []string{
			"airports · 1.2.3", "Running in mode: development [debugging]", "Tor: http://airports.onion",
			"I2P: http://airports.b32.i2p", "Listening on https://airports.example:8443",
			"Server started on December 4, 2026 at 18:19:15 EST", "Admin token (shown once): adm_example-token",
		}, absent: []string{"╭", "🚀", "🔒"}},
		{name: "boxed", width: 120, env: display.DisplayEnv{IsTerminal: true, TerminalType: "xterm-256color"}, checks: []string{
			"╭", "🚀 airports · 📦 1.2.3", "🔧 Running in mode: development [debugging]",
			"🧅 Tor: http://airports.onion", "🔗 I2P: http://airports.b32.i2p",
			"📡 Listening on https://airports.example:8443", "✅ Server started on December 4, 2026 at 18:19:15 EST",
			"Admin token (shown once): adm_example-token",
		}, absent: []string{"__|__", "Commit:", "SMTP:"}},
		{name: "lines", width: 70, env: display.DisplayEnv{IsTerminal: true, TerminalType: "xterm-256color"}, checks: []string{
			"🚀 airports · 📦 1.2.3", "🔧 Running in mode: development [debugging]", "🧅 Tor:", "Server started on",
		}, absent: []string{"╭", "__|__"}},
		{name: "medium", width: 50, env: display.DisplayEnv{IsTerminal: true, TerminalType: "xterm-256color"}, checks: []string{
			"airports · 1.2.3", "Running in mode:", "Listening on", "Server started on",
		}, absent: []string{"🚀", "╭"}},
		{name: "micro", width: 30, env: display.DisplayEnv{IsTerminal: true, TerminalType: "xterm-256color"}, checks: []string{
			"airports https://airports.example:8443\nAdmin token (shown once): adm_example-token\n",
		}, absent: []string{"1.2.3", "🚀", "╭"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			output := renderServerStartupBanner(info, terminal.TerminalSize{Cols: test.width}, test.env)
			for _, want := range test.checks {
				if !strings.Contains(output, want) {
					t.Errorf("banner missing %q: %s", want, output)
				}
			}
			for _, unwanted := range test.absent {
				if strings.Contains(output, unwanted) {
					t.Errorf("banner unexpectedly contains %q: %s", unwanted, output)
				}
			}
			if test.name == "boxed" {
				assertOrdered(t, output, []string{
					"🚀 airports · 📦 1.2.3", "🔧 Running in mode", "🧅 Tor:", "🔗 I2P:",
					"📡 Listening on", "✅ Server started on", "╰", "Admin token (shown once):",
				})
				for _, line := range strings.Split(output, "\n") {
					if strings.HasPrefix(line, "╭") || strings.HasPrefix(line, "├") || strings.HasPrefix(line, "╰") {
						if len([]rune(line)) > test.width {
							t.Errorf("box border exceeds terminal width: %q", line)
						}
					}
				}
			}
		})
	}
}

func TestServerBannerLongLineFallsBackFromBox(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	info := ServerBannerInfo{AppName: "airports", Version: "1.0", AppMode: "production", URLs: []string{"https://" + strings.Repeat("a", 100) + ".example"}}
	output := renderServerStartupBanner(info, terminal.TerminalSize{Cols: 80}, display.DisplayEnv{IsTerminal: true, TerminalType: "xterm-256color"})
	if strings.Contains(output, "╭") || !strings.Contains(output, "📡 Listening on https://") {
		t.Fatalf("long URL did not fall back to the large layout: %q", output)
	}
}

func assertOrdered(t *testing.T, output string, values []string) {
	t.Helper()
	previous := -1
	for _, value := range values {
		index := strings.Index(output, value)
		if index <= previous {
			t.Fatalf("%q is out of order in banner output %q", value, output)
		}
		previous = index
	}
}
