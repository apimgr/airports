package app

import (
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/apimgr/airports/src/config"
	"github.com/apimgr/airports/src/db"
)

const (
	dnsCredentialsValidatedAtName = "dns_validated_at"
	dnsCredentialsFingerprintName = "dns_validated_fingerprint"
)

type dnsCredentialsIdentity struct {
	Provider    string            `json:"provider"`
	Credentials map[string]string `json:"credentials"`
}

func dnsCredentialsFingerprint(cfg *config.ApplicationConfig) (string, error) {
	if cfg == nil {
		return "", errors.New("DNS credential configuration is nil")
	}
	identity := dnsCredentialsIdentity{
		Provider:    cfg.Server.SSL.LetsEncrypt.DNSProvider,
		Credentials: cfg.Server.SSL.LetsEncrypt.DNSCredentials,
	}
	encoded, err := json.Marshal(identity)
	if err != nil {
		return "", fmt.Errorf("marshal DNS credential identity: %w", err)
	}
	fingerprint := sha256.Sum256(encoded)
	return base64.StdEncoding.EncodeToString(fingerprint[:]), nil
}

func refreshDNSCredentialsValidationState(database db.Handle, cfg *config.ApplicationConfig) error {
	if database == nil {
		return nil
	}
	fingerprint, err := dnsCredentialsFingerprint(cfg)
	if err != nil {
		return err
	}
	var stored []byte
	err = database.QueryRow(`SELECT value FROM app_secrets WHERE name = ?`, dnsCredentialsFingerprintName).Scan(&stored)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read DNS credential fingerprint: %w", err)
	}
	if err == nil && string(db.DecodeAppSecret(dnsCredentialsFingerprintName, stored)) == fingerprint {
		return nil
	}
	if _, err := database.Exec(`DELETE FROM app_secrets WHERE name = ?`, dnsCredentialsValidatedAtName); err != nil {
		return fmt.Errorf("clear stale DNS credential validation time: %w", err)
	}
	return storeDNSCredentialsFingerprint(database, fingerprint)
}

func recordDNSCredentialsValidated(database db.Handle, cfg *config.ApplicationConfig, at time.Time) error {
	if database == nil {
		return nil
	}
	fingerprint, err := dnsCredentialsFingerprint(cfg)
	if err != nil {
		return err
	}
	if err := storeDNSCredentialsFingerprint(database, fingerprint); err != nil {
		return err
	}
	value := at.UTC().Format(time.RFC3339Nano)
	if _, err := database.Exec(`INSERT INTO app_secrets(name, value) VALUES(?, ?) ON CONFLICT(name) DO UPDATE SET value = excluded.value`, dnsCredentialsValidatedAtName, db.EncodeAppSecret(dnsCredentialsValidatedAtName, []byte(value))); err != nil {
		return fmt.Errorf("store DNS credential validation time: %w", err)
	}
	return nil
}

func storeDNSCredentialsFingerprint(database db.Handle, fingerprint string) error {
	if _, err := database.Exec(`INSERT INTO app_secrets(name, value) VALUES(?, ?) ON CONFLICT(name) DO UPDATE SET value = excluded.value`, dnsCredentialsFingerprintName, db.EncodeAppSecret(dnsCredentialsFingerprintName, []byte(fingerprint))); err != nil {
		return fmt.Errorf("store DNS credential fingerprint: %w", err)
	}
	return nil
}
