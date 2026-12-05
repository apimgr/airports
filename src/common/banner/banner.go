// Package banner renders responsive startup banners shared by every binary.
package banner

import (
	"os"
	"strings"

	"github.com/apimgr/airports/src/common/display"
	"github.com/apimgr/airports/src/common/terminal"
	"github.com/apimgr/airports/src/logging"
	"github.com/charmbracelet/lipgloss"
)

type Line struct {
	Icon  string
	Plain string
	Fancy string
}

func (line Line) fancy() string {
	if line.Fancy != "" {
		return line.Fancy
	}
	if line.Icon != "" {
		return line.Icon + " " + line.Plain
	}
	return line.Plain
}

// Banner describes ordered line groups, a narrow-terminal line and lines
// printed immediately after the banner in the same write.
type Banner struct {
	Groups      [][]Line
	Micro       string
	After       []string
	ForceColor  *bool
	ConfigColor *bool
	ConfigEmoji *bool
}

// Render builds the complete banner using the current terminal snapshot.
func Render(b Banner) string {
	return RenderFor(b, terminal.CurrentTerminalSize(), display.DetectDisplayEnv(), os.Getenv("NO_COLOR"))
}

// RenderFor builds a banner against explicit terminal and environment values.
func RenderFor(b Banner, size terminal.TerminalSize, env display.DisplayEnv, noColor string) string {
	plain := !env.IsTerminal || env.TerminalType == "dumb" || noColor != "" ||
		!display.EmojiEnabledFor(b.ConfigEmoji, noColor, env.TerminalType)
	color := display.ColorEnabledFor(b.ForceColor, b.ConfigColor, noColor, env)
	var output strings.Builder
	writeLines := func(fancy bool) {
		lineIndex := 0
		for _, group := range b.Groups {
			for _, line := range group {
				value := line.Plain
				if fancy {
					value = line.fancy()
				}
				if color && lineIndex == 0 {
					value = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6")).Render(value)
				}
				output.WriteString(value + "\n")
				lineIndex++
			}
		}
	}
	switch {
	case plain:
		writeLines(false)
	case size.Cols < 40:
		value := b.Micro
		if color {
			value = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6")).Render(value)
		}
		output.WriteString(value + "\n")
	case size.Cols < 60:
		writeLines(false)
	case size.Cols < 80:
		writeLines(true)
	default:
		if boxed, fits := renderBox(b.Groups, size.Cols, color); fits {
			output.WriteString(boxed)
		} else {
			writeLines(true)
		}
	}
	for _, line := range b.After {
		output.WriteString(line + "\n")
	}
	return output.String()
}

// Print renders and writes a banner atomically with respect to console logs.
func Print(b Banner) {
	value := Render(b)
	logging.ConsoleMu.Lock()
	defer logging.ConsoleMu.Unlock()
	_, _ = os.Stdout.WriteString(value)
}

func renderBox(groups [][]Line, width int, color bool) (string, bool) {
	inner := 0
	for _, group := range groups {
		for _, line := range group {
			inner = max(inner, lipgloss.Width(line.fancy()))
		}
	}
	if inner+6 > width {
		return "", false
	}
	bar := strings.Repeat("─", inner+4)
	var output strings.Builder
	output.WriteString("╭" + bar + "╮\n")
	firstGroup := true
	firstLine := true
	for _, group := range groups {
		if len(group) == 0 {
			continue
		}
		if !firstGroup {
			output.WriteString("├" + bar + "┤\n")
		}
		firstGroup = false
		for _, line := range group {
			value := line.fancy()
			if color && firstLine {
				value = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6")).Render(value)
			}
			firstLine = false
			padding := strings.Repeat(" ", inner-lipgloss.Width(line.fancy()))
			output.WriteString("│  " + value + padding + "  │\n")
		}
	}
	output.WriteString("╰" + bar + "╯\n")
	return output.String(), true
}

// BannerConfig contains the startup details used by the interactive client.
type BannerConfig struct {
	AppName     string
	Version     string
	URLs        []string
	ForceColor  *bool
	ConfigColor *bool
	ConfigEmoji *bool
}

// PrintStartupBanner writes the client banner through the shared renderer.
func PrintStartupBanner(config BannerConfig) {
	if config.AppName == "" {
		config.AppName = "airports-cli"
	}
	if config.Version == "" {
		config.Version = "unknown"
	}
	groups := [][]Line{{{Plain: config.AppName + " · " + config.Version, Fancy: "🚀 " + config.AppName + " · 📦 " + config.Version}}}
	micro := config.AppName
	if len(config.URLs) > 0 && config.URLs[0] != "" {
		groups = append(groups, []Line{{Icon: "📡", Plain: "Server: " + config.URLs[0]}})
		micro += " " + config.URLs[0]
	}
	Print(Banner{Groups: groups, Micro: micro, ForceColor: config.ForceColor, ConfigColor: config.ConfigColor, ConfigEmoji: config.ConfigEmoji})
}
