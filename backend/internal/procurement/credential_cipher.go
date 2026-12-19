package procurement

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
)

// CredentialCipher is isolated from ML OAuth credentials. The caller supplies
// a server-side key; no key or plaintext is persisted or returned by repository reads.
type CredentialCipher struct {
	aead  cipher.AEAD
	keyID string
}

func NewCredentialCipher(key []byte, keyID string) (*CredentialCipher, error) {
	if len(key) != 32 || strings.TrimSpace(keyID) != keyID || keyID == "" || len(keyID) > 64 {
		return nil, errors.New("invalid procurement credential key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &CredentialCipher{aead: aead, keyID: keyID}, nil
}

func (c *CredentialCipher) aad(owner, account string) []byte {
	b, _ := json.Marshal([]string{"procurement", "hxy", owner, account, c.keyID})
	return b
}

func (c *CredentialCipher) Seal(owner, account, secret string) ([]byte, error) {
	if c == nil || c.aead == nil || owner == "" || account == "" || secret == "" || len(secret) > 8000 {
		return nil, ErrInvalid
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, errors.New("procurement credential nonce generation failed")
	}
	out := append([]byte{1}, nonce...)
	return c.aead.Seal(out, nonce, []byte(secret), c.aad(owner, account)), nil
}

func (c *CredentialCipher) Open(owner, account string, blob []byte) (string, error) {
	if c == nil || c.aead == nil || len(blob) < 1+c.aead.NonceSize()+c.aead.Overhead() || blob[0] != 1 {
		return "", ErrInvalid
	}
	end := 1 + c.aead.NonceSize()
	plain, err := c.aead.Open(nil, blob[1:end], blob[end:], c.aad(owner, account))
	if err != nil {
		return "", errors.New("procurement credential authentication failed")
	}
	return string(plain), nil
}
