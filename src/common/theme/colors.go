// Package theme defines the shared color palette used across all client
// surfaces (Web CSS, Swagger, GraphiQL today; future CLI/TUI/GUI clients
// per AI.md PART 32).
package theme

// ThemePalette carries the shared semantic colors used by non-web clients.
// The web values live in src/server/static/css/common.css, and tests compare
// every shared role here against that authoritative CSS palette.
type ThemePalette struct {
	Background string `json:"background"`
	Foreground string `json:"foreground"`
	Primary    string `json:"primary"`
	Secondary  string `json:"secondary"`
	Accent     string `json:"accent"`
	Success    string `json:"success"`
	Warning    string `json:"warning"`
	Error      string `json:"error"`
	Info       string `json:"info"`
	Border     string `json:"border"`
	Muted      string `json:"muted"`
}

// ThemePaletteDark is the Dracula-based dark palette (AI.md's literal spec).
var ThemePaletteDark = ThemePalette{
	Background: "#282a36",
	Foreground: "#f8f8f2",
	Primary:    "#bd93f9",
	Secondary:  "#50fa7b",
	Accent:     "#ff79c6",
	Success:    "#50fa7b",
	Warning:    "#ffb86c",
	Error:      "#ff5555",
	Info:       "#8be9fd",
	Border:     "#44475a",
	Muted:      "#939fcc",
}

// ThemePaletteLight is the GitHub-Light-based light palette (AI.md's
// literal spec).
var ThemePaletteLight = ThemePalette{
	Background: "#ffffff",
	Foreground: "#1f2328",
	Primary:    "#0969da",
	Secondary:  "#1a7f37",
	Accent:     "#8250df",
	Success:    "#1a7f37",
	Warning:    "#9a6700",
	Error:      "#d1242f",
	Info:       "#075bb8",
	Border:     "#d1d9e0",
	Muted:      "#59636e",
}
