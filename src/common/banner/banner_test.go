package banner

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/apimgr/airports/src/common/display"
	"github.com/apimgr/airports/src/common/terminal"
)

func TestPrintStartupBannerIncludesApplicationName(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = writer
	PrintStartupBanner(BannerConfig{AppName: "Airports Client", Version: "1.2.3"})
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	os.Stdout = original
	var output bytes.Buffer
	if _, err := io.Copy(&output, reader); err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "Airports Client") {
		t.Fatalf("startup banner omitted application name: %q", output.String())
	}
}

func TestRenderUsesSharedResponsiveLayouts(t *testing.T) {
	banner := Banner{
		Groups: [][]Line{
			{{Plain: "airports · 1.2.3", Fancy: "🚀 airports · 📦 1.2.3"}},
			{{Icon: "📡", Plain: "Server: https://api.example.test"}},
		},
		Micro: "airports-cli https://api.example.test", After: []string{"Admin token (shown once): adm_test"},
	}
	tty := display.DisplayEnv{IsTerminal: true, TerminalType: "xterm-256color"}
	for _, test := range []struct {
		name, want, absent string
		width              int
	}{
		{name: "small", width: 39, want: "airports-cli https://api.example.test\nAdmin token", absent: "1.2.3"},
		{name: "medium", width: 50, want: "airports · 1.2.3\nServer: https://api.example.test", absent: "🚀"},
		{name: "large", width: 70, want: "🚀 airports · 📦 1.2.3\n📡 Server:", absent: "╭"},
		{name: "x-large", width: 120, want: "╭", absent: ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			output := RenderFor(banner, terminal.TerminalSize{Cols: test.width}, tty, "")
			if !strings.Contains(output, test.want) {
				t.Fatalf("layout omitted %q: %q", test.want, output)
			}
			if test.absent != "" && strings.Contains(output, test.absent) {
				t.Fatalf("layout unexpectedly contains %q: %q", test.absent, output)
			}
			if !strings.HasSuffix(output, "Admin token (shown once): adm_test\n") {
				t.Fatalf("after-lines were not kept after the banner: %q", output)
			}
		})
	}
}

func TestRenderPlainForNoColorAndDumbTerm(t *testing.T) {
	banner := Banner{Groups: [][]Line{{{Icon: "🚀", Plain: "airports", Fancy: "🚀 airports"}}}}
	for _, test := range []struct {
		name    string
		env     display.DisplayEnv
		noColor string
	}{
		{name: "non tty", env: display.DisplayEnv{TerminalType: "xterm"}},
		{name: "no color", env: display.DisplayEnv{IsTerminal: true, TerminalType: "xterm"}, noColor: "1"},
		{name: "dumb terminal", env: display.DisplayEnv{IsTerminal: true, TerminalType: "dumb"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := RenderFor(banner, terminal.TerminalSize{Cols: 120}, test.env, test.noColor)
			if got != "airports\n" {
				t.Fatalf("plain banner = %q, want undecorated line", got)
			}
		})
	}
}

func TestDumbTermOnlyAllowsForcedColorAndNeverEmoji(t *testing.T) {
	banner := Banner{Groups: [][]Line{{{Icon: "🚀", Plain: "airports", Fancy: "🚀 airports"}}}}
	configColor := true
	term := display.DisplayEnv{IsTerminal: true, TerminalType: "dumb"}
	configured := RenderFor(Banner{Groups: banner.Groups, ConfigColor: &configColor}, terminal.TerminalSize{Cols: 120}, term, "")
	if strings.Contains(configured, "\x1b[") || strings.ContainsAny(configured, "🚀") {
		t.Fatalf("configured color or emoji escaped TERM=dumb guard: %q", configured)
	}
	forceColor := true
	forced := RenderFor(Banner{Groups: banner.Groups, ForceColor: &forceColor}, terminal.TerminalSize{Cols: 120}, term, "")
	if strings.ContainsAny(forced, "🚀") {
		t.Fatalf("forced color enabled emoji under TERM=dumb: %q", forced)
	}
}
