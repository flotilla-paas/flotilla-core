package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const keySize = 32

type Sealer struct {
	kek []byte
}

func LoadOrCreateSealer(path string) (*Sealer, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(path)
	if err == nil {
		if len(b) != keySize {
			return nil, fmt.Errorf("master key at %s has wrong size %d (expected %d)", path, len(b), keySize)
		}
		return &Sealer{kek: b}, nil
	}
	if !os.IsNotExist(err) {
		return nil, err
	}

	kek := make([]byte, keySize)
	if _, err := io.ReadFull(rand.Reader, kek); err != nil {
		return nil, err
	}

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, kek, 0o600); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return nil, err
	}
	return &Sealer{kek: kek}, nil
}

func gcmSeal(key, plaintext []byte) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ct := g.Seal(nonce, nonce, plaintext, nil)
	return base64.StdEncoding.EncodeToString(ct), nil
}

func gcmOpen(key []byte, b64 string) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, err
	}
	if len(raw) < g.NonceSize() {
		return nil, errors.New("ciphertext too short")
	}
	nonce, ct := raw[:g.NonceSize()], raw[g.NonceSize():]
	return g.Open(nil, nonce, ct, nil)
}

func (s *Sealer) Seal(plaintext string) (string, error) {
	dek := make([]byte, keySize)
	if _, err := io.ReadFull(rand.Reader, dek); err != nil {
		return "", err
	}
	ct, err := gcmSeal(dek, []byte(plaintext))
	if err != nil {
		return "", err
	}
	wrapped, err := gcmSeal(s.kek, dek)
	if err != nil {
		return "", err
	}
	return wrapped + ":" + ct, nil
}

func (s *Sealer) Open(sealed string) (string, error) {
	parts := strings.SplitN(sealed, ":", 2)
	if len(parts) != 2 {
		return "", errors.New("malformed sealed value")
	}
	dek, err := gcmOpen(s.kek, parts[0])
	if err != nil {
		return "", fmt.Errorf("unwrap dek: %w", err)
	}
	pt, err := gcmOpen(dek, parts[1])
	if err != nil {
		return "", fmt.Errorf("decrypt value: %w", err)
	}
	return string(pt), nil
}
