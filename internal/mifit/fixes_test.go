package mifit

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
)

func TestSecretEncryptDecryptRoundTripAndLegacyCompat(t *testing.T) {
	plain := []byte(`{"cuser_id":"123","pass_token":"tok"}`)
	enc, err := encryptSecret(plain)
	if err != nil {
		t.Fatalf("encryptSecret: %v", err)
	}
	if !strings.HasPrefix(enc, dpapiPrefix) {
		t.Fatalf("expected dpapi prefix on Windows, got %q", enc)
	}
	got, err := decryptSecret(enc)
	if err != nil {
		t.Fatalf("decryptSecret(dpapi): %v", err)
	}
	if string(got) != string(plain) {
		t.Fatalf("mismatch: got %q want %q", got, plain)
	}

	// 验证对旧版 AES-GCM 无前缀格式的向后兼容解密
	block, err := aes.NewCipher(localKey())
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("NewGCM: %v", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	_, _ = rand.Read(nonce)
	legacy := base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, plain, nil))
	gotLegacy, err := decryptSecret(legacy)
	if err != nil {
		t.Fatalf("decryptSecret(legacy): %v", err)
	}
	if string(gotLegacy) != string(plain) {
		t.Fatalf("legacy mismatch: got %q want %q", gotLegacy, plain)
	}
}

func TestQuoteIdent(t *testing.T) {
	if got := quoteIdent(`users"bad`); got != `"users""bad"` {
		t.Fatalf("quoteIdent failed: %q", got)
	}
}
