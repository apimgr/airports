package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

const dnsCredentialPrefix = "enc:v1:"

// EncryptDNSCredential encrypts one credential value with AES-256-GCM.
func EncryptDNSCredential(encryptionKey, plaintext string) (string, error) {
	block, err := configuredAESCipher(encryptionKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("initialize AES-GCM: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("generate encryption nonce: %w", err)
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return dnsCredentialPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptDNSCredential decrypts one enc:v1 credential value in memory.
func DecryptDNSCredential(encryptionKey, encoded string) (string, error) {
	if !strings.HasPrefix(encoded, dnsCredentialPrefix) {
		return "", fmt.Errorf("DNS credential is not encrypted with enc:v1")
	}
	sealed, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, dnsCredentialPrefix))
	if err != nil {
		return "", fmt.Errorf("invalid encrypted DNS credential encoding")
	}
	block, err := configuredAESCipher(encryptionKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("initialize AES-GCM: %w", err)
	}
	if len(sealed) < gcm.NonceSize() {
		return "", fmt.Errorf("encrypted DNS credential is truncated")
	}
	plaintext, err := gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], nil)
	if err != nil {
		return "", fmt.Errorf("decrypt DNS credential")
	}
	return string(plaintext), nil
}

// EncryptDNSCredentialsMap encrypts each credential independently.
func EncryptDNSCredentialsMap(encryptionKey string, credentials map[string]string) (map[string]string, error) {
	result := make(map[string]string, len(credentials))
	for name, value := range credentials {
		if strings.HasPrefix(value, dnsCredentialPrefix) {
			result[name] = value
			continue
		}
		encrypted, err := EncryptDNSCredential(encryptionKey, value)
		if err != nil {
			return nil, fmt.Errorf("encrypt DNS credential %q: %w", name, err)
		}
		result[name] = encrypted
	}
	return result, nil
}

// DecryptDNSCredentialsMap decrypts each encrypted credential value.
func DecryptDNSCredentialsMap(encryptionKey string, credentials map[string]string) (map[string]string, error) {
	result := make(map[string]string, len(credentials))
	for name, value := range credentials {
		plaintext, err := DecryptDNSCredential(encryptionKey, value)
		if err != nil {
			return nil, fmt.Errorf("decrypt DNS credential %q: %w", name, err)
		}
		result[name] = plaintext
	}
	return result, nil
}

// DecryptLegacyDNSCredentials opens the former encrypted JSON blob format.
func DecryptLegacyDNSCredentials(encryptionKey, encoded string) (map[string]string, error) {
	var plaintext []byte
	if strings.HasPrefix(encoded, dnsCredentialPrefix) {
		value, err := DecryptDNSCredential(encryptionKey, encoded)
		if err != nil {
			return nil, err
		}
		plaintext = []byte(value)
	} else {
		sealed, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return nil, fmt.Errorf("invalid legacy DNS credential encoding")
		}
		key := sha256.Sum256([]byte(encryptionKey))
		block, err := aes.NewCipher(key[:])
		if err != nil {
			return nil, fmt.Errorf("initialize legacy DNS credential cipher: %w", err)
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return nil, fmt.Errorf("initialize legacy DNS credential AES-GCM: %w", err)
		}
		if len(sealed) < gcm.NonceSize() {
			return nil, fmt.Errorf("legacy DNS credential ciphertext is truncated")
		}
		plaintext, err = gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], nil)
		if err != nil {
			return nil, fmt.Errorf("decrypt legacy DNS credentials")
		}
	}
	var credentials map[string]string
	if err := json.Unmarshal(plaintext, &credentials); err != nil || credentials == nil {
		return nil, fmt.Errorf("legacy DNS credentials are not a string map")
	}
	return credentials, nil
}

func configuredAESCipher(encryptionKey string) (cipher.Block, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encryptionKey))
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("security.encryption_key must be a base64-encoded 32-byte AES key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("initialize AES cipher: %w", err)
	}
	return block, nil
}
