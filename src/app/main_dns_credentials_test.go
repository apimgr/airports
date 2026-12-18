package app

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/apimgr/airports/src/config"
	"github.com/apimgr/airports/src/db"
)

func TestDNSCredentialsValidationTimestampTracksConfiguration(t *testing.T) {
	store, err := db.OpenSQLite(filepath.Join(newMainTestDir(t), "server.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	cfg := config.DefaultApplicationConfig()
	cfg.Server.SSL.LetsEncrypt.DNSProvider = "cloudflare"
	cfg.Server.SSL.LetsEncrypt.DNSCredentials = map[string]string{"CF_DNS_API_TOKEN": "enc:v1:first"}
	if err := refreshDNSCredentialsValidationState(store, cfg); err != nil {
		t.Fatalf("initialize DNS credential fingerprint: %v", err)
	}
	if err := recordDNSCredentialsValidated(store, cfg, time.Date(2026, 12, 18, 16, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("record DNS credential validation: %v", err)
	}
	var stored []byte
	if err := store.QueryRow(`SELECT value FROM app_secrets WHERE name = ?`, dnsCredentialsValidatedAtName).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if got, want := string(db.DecodeAppSecret(dnsCredentialsValidatedAtName, stored)), "2026-12-18T16:00:00Z"; got != want {
		t.Fatalf("DNS credential validation time = %q, want %q", got, want)
	}
	if err := refreshDNSCredentialsValidationState(store, cfg); err != nil {
		t.Fatalf("refresh unchanged DNS credential fingerprint: %v", err)
	}
	if err := store.QueryRow(`SELECT value FROM app_secrets WHERE name = ?`, dnsCredentialsValidatedAtName).Scan(&stored); err != nil {
		t.Fatalf("unchanged credentials lost validation time: %v", err)
	}
	cfg.Server.SSL.LetsEncrypt.DNSCredentials["CF_DNS_API_TOKEN"] = "enc:v1:changed"
	if err := refreshDNSCredentialsValidationState(store, cfg); err != nil {
		t.Fatalf("refresh changed DNS credential fingerprint: %v", err)
	}
	if err := store.QueryRow(`SELECT value FROM app_secrets WHERE name = ?`, dnsCredentialsValidatedAtName).Scan(&stored); err != sql.ErrNoRows {
		t.Fatalf("changed credentials retained validation time: scan error = %v", err)
	}
	if err := recordDNSCredentialsValidated(store, cfg, time.Now().UTC()); err != nil {
		t.Fatalf("record validation after credential change: %v", err)
	}
	cfg.Server.SSL.LetsEncrypt.DNSProvider = "route53"
	if err := refreshDNSCredentialsValidationState(store, cfg); err != nil {
		t.Fatalf("refresh changed DNS provider fingerprint: %v", err)
	}
	if err := store.QueryRow(`SELECT value FROM app_secrets WHERE name = ?`, dnsCredentialsValidatedAtName).Scan(&stored); err != sql.ErrNoRows {
		t.Fatalf("changed provider retained validation time: scan error = %v", err)
	}
}
