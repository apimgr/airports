package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestLoadBrandingDropIn(t *testing.T) {
	configDir := newTestDir(t)
	dropInDir := filepath.Join(configDir, "server.d")
	if err := os.Mkdir(dropInDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dropInDir, "branding.yml")
	if err := os.WriteFile(path, []byte("server:\n  branding:\n    title: Custom airports\n    content:\n      about:\n        format: md\n        body:\n          default: About text\n          fr: Texte à propos\nweb:\n  ui:\n    theme: light\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultApplicationConfig()
	if err := loadBrandingDropIn(cfg, configDir); err != nil {
		t.Fatalf("loadBrandingDropIn() error = %v", err)
	}
	if cfg.Server.Branding.Title != "Custom airports" || cfg.Web.UI.Theme != "light" {
		t.Fatalf("branding drop-in values were not loaded: %+v / %+v", cfg.Server.Branding, cfg.Web.UI)
	}
	content, ok := cfg.Server.Branding.Content["about"]
	if !ok || content.Format != "md" {
		t.Fatalf("about page content was not loaded: %+v", cfg.Server.Branding.Content)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("branding drop-in mode = %04o, want 0600", got)
	}
}

func TestLoadBrandingDropInMergesEveryOrderedAreaFile(t *testing.T) {
	configDir := newTestDir(t)
	dropInDir := filepath.Join(configDir, "server.d")
	if err := os.Mkdir(dropInDir, 0o700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"10-first.yml":      "server:\n  branding:\n    title: First\n    tagline: First tagline\n  seo:\n    keywords: [one, two]\n",
		"20-second.yaml":    "server:\n  branding:\n    title: Second\n  seo:\n    keywords: [later]\n",
		".hidden.yml":       "server:\n  branding:\n    title: Hidden\n",
		"30-ignore.yml.bak": "server:\n  branding:\n    title: Backup\n",
	}
	for name, contents := range files {
		if err := os.WriteFile(filepath.Join(dropInDir, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dropInDir, "nested.yml"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultApplicationConfig()
	if err := loadBrandingDropIn(cfg, configDir); err != nil {
		t.Fatalf("loadBrandingDropIn() error = %v", err)
	}
	if cfg.Server.Branding.Title != "Second" || cfg.Server.Branding.Tagline != "First tagline" {
		t.Fatalf("ordered map merge = title %q, tagline %q", cfg.Server.Branding.Title, cfg.Server.Branding.Tagline)
	}
	if len(cfg.Server.SEO.Keywords) != 1 || cfg.Server.SEO.Keywords[0] != "later" {
		t.Fatalf("later list = %#v, want complete replacement", cfg.Server.SEO.Keywords)
	}
}

func TestLoadBrandingDropInIgnoresInvalidFileWithoutPartialChanges(t *testing.T) {
	configDir := newTestDir(t)
	dropInDir := filepath.Join(configDir, "server.d")
	if err := os.Mkdir(dropInDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dropInDir, "10-good.yml"), []byte("server:\n  branding:\n    title: Good\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dropInDir, "20-invalid.yml"), []byte("server:\n  branding:\n    title: Partial\n    description: [bad\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultApplicationConfig()
	if err := loadBrandingDropIn(cfg, configDir); err != nil {
		t.Fatalf("loadBrandingDropIn() error = %v", err)
	}
	if cfg.Server.Branding.Title != "Good" || cfg.Server.Branding.Description != "" {
		t.Fatalf("invalid drop-in partially changed config: %+v", cfg.Server.Branding)
	}
}

func TestGenerateConfigYAMLKeepsAllSettingsInBaseFile(t *testing.T) {
	cfg := DefaultApplicationConfig()
	cfg.Server.Branding.Title = "Configured Airports"
	generated := generateConfigYAML(cfg)
	var document map[string]interface{}
	if err := yaml.Unmarshal([]byte(generated), &document); err != nil {
		t.Fatalf("generated config is invalid YAML: %v", err)
	}
	if _, ok := document["branding"]; !ok {
		t.Fatal("generated server.yml omitted top-level branding")
	}
	if _, ok := document["seo"]; !ok {
		t.Fatal("generated server.yml omitted top-level SEO")
	}
	if _, ok := document["web"]; !ok {
		t.Fatal("generated server.yml omitted the web section")
	}
}

func TestConfigDropInDirectoryMigratesLegacyDirectory(t *testing.T) {
	configDir := newTestDir(t)
	legacyDir := filepath.Join(configDir, "yaml.d")
	if err := os.Mkdir(legacyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	legacyFile := filepath.Join(legacyDir, "10-operator.yml")
	if err := os.WriteFile(legacyFile, []byte("server:\n  branding:\n    title: Legacy drop-in\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(configDir, "server.d")
	if got := configDropInDirectory(configDir); got != want {
		t.Fatalf("configDropInDirectory() = %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(want, "10-operator.yml")); err != nil {
		t.Fatalf("legacy drop-in was not preserved by directory rename: %v", err)
	}
	if _, err := os.Stat(legacyDir); !os.IsNotExist(err) {
		t.Fatalf("legacy directory still exists after migration: %v", err)
	}
}

func TestLoadApplicationConfigMergesBaseAndDropInsWithoutSplitting(t *testing.T) {
	resetGlobalState(t)
	configDir := newTestDir(t)
	serverPath := filepath.Join(configDir, "server.yml")
	if err := os.WriteFile(serverPath, []byte("branding:\n  title: Base title\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dropInDir := filepath.Join(configDir, "server.d")
	if err := os.Mkdir(dropInDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dropInDir, "20-override.yml"), []byte("branding:\n  title: Drop-in title\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadApplicationConfig(serverPath)
	if err != nil {
		t.Fatalf("LoadApplicationConfig() error = %v", err)
	}
	if cfg.Server.Branding.Title != "Drop-in title" {
		t.Fatalf("merged title = %q, want drop-in value", cfg.Server.Branding.Title)
	}
	if _, err := os.Stat(filepath.Join(configDir, "server.d", "branding.yml")); !os.IsNotExist(err) {
		t.Fatalf("loader split base settings into a new drop-in: %v", err)
	}
}

func TestConfigUpdateWritesBackToSupplyingDropIn(t *testing.T) {
	resetGlobalState(t)
	configDir := newTestDir(t)
	serverPath := filepath.Join(configDir, "server.yml")
	baseYAML := "branding:\n  title: Base title\nweb:\n  ui:\n    theme: dark\n"
	if err := os.WriteFile(serverPath, []byte(baseYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	dropInDir := filepath.Join(configDir, "server.d")
	if err := os.Mkdir(dropInDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dropInPath := filepath.Join(dropInDir, "20-branding.yml")
	dropInYAML := "# Managed branding\nbranding:\n  # Product title\n  title: Drop-in title   # keep this inline exactly\nweb:\n  ui:\n    theme: 'dark'  # preserve exact style\n"
	if err := os.WriteFile(dropInPath, []byte(dropInYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadApplicationConfig(serverPath)
	if err != nil {
		t.Fatalf("LoadApplicationConfig() error = %v", err)
	}
	cfg.Server.Branding.Title = "Updated title"
	if err := SaveApplicationConfig(serverPath, cfg); err != nil {
		t.Fatalf("SaveApplicationConfig() error = %v", err)
	}
	baseData, err := os.ReadFile(serverPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(baseData) != baseYAML {
		t.Fatalf("base config changed during drop-in update:\n%s", baseData)
	}
	dropInData, err := os.ReadFile(dropInPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(dropInData), "# Managed branding") || !strings.Contains(string(dropInData), "# Product title") || !strings.Contains(string(dropInData), "title: Updated title   # keep this inline exactly") {
		t.Fatalf("drop-in update did not preserve comments and update the source key:\n%s", dropInData)
	}
	if !strings.Contains(string(dropInData), "theme: 'dark'  # preserve exact style\n") {
		t.Fatalf("drop-in update changed unrelated source bytes:\n%s", dropInData)
	}
}
