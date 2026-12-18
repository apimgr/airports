package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
)

func TestDNSCredentialEncryptionRoundTrip(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	want := "credential-value"
	encoded, err := EncryptDNSCredential(key, want)
	if err != nil {
		t.Fatalf("EncryptDNSCredential() error = %v", err)
	}
	if !strings.HasPrefix(encoded, dnsCredentialPrefix) {
		t.Fatalf("encrypted credential prefix = %q", encoded[:min(len(encoded), len(dnsCredentialPrefix))])
	}
	got, err := DecryptDNSCredential(key, encoded)
	if err != nil {
		t.Fatalf("DecryptDNSCredential() error = %v", err)
	}
	if got != want {
		t.Fatalf("DecryptDNSCredential() = %q, want %q", got, want)
	}
}

func TestDNSCredentialEncryptionRejectsInvalidValues(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	for _, encoded := range []string{"plaintext", dnsCredentialPrefix + "%%%"} {
		if _, err := DecryptDNSCredential(key, encoded); err == nil {
			t.Errorf("DecryptDNSCredential(%q) succeeded, want an error", encoded)
		}
	}
}

func TestDNSCredentialMapAndLegacyJSONRoundTrip(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	credentials := map[string]string{"CF_DNS_API_TOKEN": "token", "CF_API_EMAIL": "user@example.test"}
	encrypted, err := EncryptDNSCredentialsMap(key, credentials)
	if err != nil {
		t.Fatalf("EncryptDNSCredentialsMap() error = %v", err)
	}
	for name, value := range encrypted {
		if !strings.HasPrefix(value, dnsCredentialPrefix) {
			t.Errorf("encrypted %s lacks enc:v1 prefix", name)
		}
	}
	decrypted, err := DecryptDNSCredentialsMap(key, encrypted)
	if err != nil {
		t.Fatalf("DecryptDNSCredentialsMap() error = %v", err)
	}
	if len(decrypted) != len(credentials) {
		t.Fatalf("decrypted credential count = %d, want %d", len(decrypted), len(credentials))
	}
	for name, want := range credentials {
		if got := decrypted[name]; got != want {
			t.Errorf("decrypted %s = %q, want %q", name, got, want)
		}
	}

	legacyValue := `{"CF_DNS_API_TOKEN":"legacy-token"}`
	legacyEncoded, err := EncryptDNSCredential(key, legacyValue)
	if err != nil {
		t.Fatalf("EncryptDNSCredential(legacy JSON) error = %v", err)
	}
	legacy, err := DecryptLegacyDNSCredentials(key, legacyEncoded)
	if err != nil {
		t.Fatalf("DecryptLegacyDNSCredentials() error = %v", err)
	}
	if legacy["CF_DNS_API_TOKEN"] != "legacy-token" {
		t.Fatalf("legacy credential = %q, want %q", legacy["CF_DNS_API_TOKEN"], "legacy-token")
	}
}

func TestDecryptLegacyDNSCredentialBlob(t *testing.T) {
	encryptionKey := "legacy-encryption-key"
	key := sha256.Sum256([]byte(encryptionKey))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	plaintext := `{"CF_DNS_API_TOKEN":"previous-format-token"}`
	encoded := base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, []byte(plaintext), nil))
	credentials, err := DecryptLegacyDNSCredentials(encryptionKey, encoded)
	if err != nil {
		t.Fatalf("DecryptLegacyDNSCredentials() error = %v", err)
	}
	if credentials["CF_DNS_API_TOKEN"] != "previous-format-token" {
		t.Fatalf("legacy token = %q, want %q", credentials["CF_DNS_API_TOKEN"], "previous-format-token")
	}
}
