package ssl

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/apimgr/airports/src/common/secret"
)

// EncryptDNSCredential encrypts one credential value with the configured
// AES-256-GCM key using the shared enc:v1 representation.
func EncryptDNSCredential(encryptionKey, plaintext string) (string, error) {
	return secret.EncryptDNSCredential(encryptionKey, plaintext)
}

// DecryptDNSCredential decrypts one enc:v1 credential value in memory.
func DecryptDNSCredential(encryptionKey, encoded string) (string, error) {
	return secret.DecryptDNSCredential(encryptionKey, encoded)
}

// EncryptDNSCredentialsMap encrypts each lego credential independently.
func EncryptDNSCredentialsMap(encryptionKey string, credentials map[string]string) (map[string]string, error) {
	return secret.EncryptDNSCredentialsMap(encryptionKey, credentials)
}

// DecryptDNSCredentialsMap decrypts each encrypted lego credential value.
func DecryptDNSCredentialsMap(encryptionKey string, credentials map[string]string) (map[string]string, error) {
	return secret.DecryptDNSCredentialsMap(encryptionKey, credentials)
}

// DecryptLegacyDNSCredentials opens the former encrypted JSON blob format.
func DecryptLegacyDNSCredentials(encryptionKey, encoded string) (map[string]string, error) {
	return secret.DecryptLegacyDNSCredentials(encryptionKey, encoded)
}

// EncryptDNSCredentials encodes the legacy JSON-blob format. New config
// writes use EncryptDNSCredentialsMap and store one enc:v1 value per field.
func EncryptDNSCredentials(encryptionKey string, creds map[string]string) (string, error) {
	if encryptionKey == "" {
		return "", fmt.Errorf("server.security.encryption_key is not configured")
	}
	plaintext, err := json.Marshal(creds)
	if err != nil {
		return "", fmt.Errorf("failed to marshal dns credentials: %w", err)
	}

	block, err := newAESCipher(encryptionKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("failed to init AES-GCM: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("failed to generate nonce: %w", err)
	}

	sealed := gcm.Seal(nonce, nonce, plaintext, nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptDNSCredentials opens the legacy JSON-blob format, returning the
// provider's plaintext credential fields. Never log or expose the map.
func DecryptDNSCredentials(encryptionKey, encoded string) (map[string]string, error) {
	if encryptionKey == "" {
		return nil, fmt.Errorf("server.security.encryption_key is not configured")
	}
	if encoded == "" {
		return map[string]string{}, nil
	}

	sealed, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("failed to decode dns credentials: %w", err)
	}

	block, err := newAESCipher(encryptionKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("failed to init AES-GCM: %w", err)
	}
	nonceSize := gcm.NonceSize()
	if len(sealed) < nonceSize {
		return nil, fmt.Errorf("dns credentials ciphertext too short")
	}
	nonce, ciphertext := sealed[:nonceSize], sealed[nonceSize:]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt dns credentials: %w", err)
	}

	creds := map[string]string{}
	if err := json.Unmarshal(plaintext, &creds); err != nil {
		return nil, fmt.Errorf("failed to unmarshal dns credentials: %w", err)
	}
	return creds, nil
}

// newAESCipher derives a 32-byte AES-256 key from an arbitrary-length
// operator-supplied key string via SHA-256.
func newAESCipher(encryptionKey string) (cipher.Block, error) {
	sum := sha256.Sum256([]byte(encryptionKey))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return nil, fmt.Errorf("failed to init AES cipher: %w", err)
	}
	return block, nil
}
