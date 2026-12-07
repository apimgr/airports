package notify

import (
	"testing"

	"github.com/apimgr/airports/src/config"
)

func TestGlobalVarsDefaults(t *testing.T) {
	cfg := &config.ApplicationConfig{}
	vars := GlobalVars(cfg)

	if vars["app_name"] != defaultAppName {
		t.Errorf("app_name = %q, want %q", vars["app_name"], defaultAppName)
	}
	if vars["fqdn"] != "" {
		t.Errorf("fqdn = %q, want empty when unresolved", vars["fqdn"])
	}
	if vars["app_url"] != "" {
		t.Errorf("app_url = %q, want empty when unresolved", vars["app_url"])
	}
	for _, key := range []string{"onion_url", "onion_address", "i2p_url", "i2p_address"} {
		if vars[key] != "" {
			t.Errorf("%s = %q, want empty", key, vars[key])
		}
	}
	if vars["year"] == "" {
		t.Error("year is empty")
	}
	if vars["timestamp"] == "" {
		t.Error("timestamp is empty")
	}
}

func TestGlobalVarsCustomBrandingAndSSL(t *testing.T) {
	cfg := &config.ApplicationConfig{}
	cfg.Server.Branding.Title = "My Airports"
	cfg.Server.FQDN = "example.com"
	cfg.Server.SSL.Enabled = true
	cfg.Server.Notifications.Email.ReplyTo = "reply@example.com"

	vars := GlobalVars(cfg)

	if vars["app_name"] != "My Airports" {
		t.Errorf("app_name = %q", vars["app_name"])
	}
	if vars["fqdn"] != "example.com" {
		t.Errorf("fqdn = %q", vars["fqdn"])
	}
	if vars["app_url"] != "https://example.com" {
		t.Errorf("app_url = %q, want https scheme when SSL enabled", vars["app_url"])
	}
	if vars["notification_reply_to"] != "reply@example.com" {
		t.Errorf("notification_reply_to = %q", vars["notification_reply_to"])
	}
}

func TestGlobalVarsUsesTLSListenerAndKeepsUnresolvedOriginEmpty(t *testing.T) {
	cfg := &config.ApplicationConfig{}
	cfg.Server.Port = "8080,443"
	vars := GlobalVars(cfg)
	if vars["fqdn"] != "" || vars["app_url"] != "" {
		t.Fatalf("unresolved origin variables = (%q, %q), want empty", vars["fqdn"], vars["app_url"])
	}
	cfg.Server.FQDN = "airports.example"
	vars = GlobalVars(cfg)
	if vars["app_url"] != "https://airports.example" {
		t.Errorf("app_url = %q, want HTTPS from the dual TLS listener", vars["app_url"])
	}
}
