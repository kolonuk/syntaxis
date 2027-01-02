// SPDX-License-Identifier: GPL-2.0-or-later

// Package vault encrypts secrets at rest with AES-256-GCM.
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
)

const version byte = 1

// ErrWrongMasterKey is returned by Seal on a vault that was locked because the master key is not the
// one that sealed the data already in the database: writing with it would corrupt that data.
var ErrWrongMasterKey = errors.New("vault: the master key does not match the one this database was sealed with")

// Vault encrypts and decrypts small secrets with a master key.
type Vault struct {
	aead   cipher.AEAD
	locked atomic.Bool
}

// Lock makes every later Seal fail with ErrWrongMasterKey. Opening is unaffected (it simply fails
// for what the key cannot open).
func (v *Vault) Lock() { v.locked.Store(true) }

// Locked reports whether Lock was called.
func (v *Vault) Locked() bool { return v.locked.Load() }

// New creates a Vault from a 32-byte key.
func New(key []byte) (*Vault, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("vault: key must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Vault{aead: aead}, nil
}

// GenerateKey returns a new random base64-encoded 32-byte key.
func GenerateKey() (string, error) {
	k := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, k); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(k), nil
}

// Seal encrypts plaintext. The associated data (e.g. owner + name) binds the
// ciphertext to its row so it cannot be swapped between users.
func (v *Vault) Seal(plaintext []byte, aad string) ([]byte, error) {
	if v.locked.Load() {
		return nil, ErrWrongMasterKey
	}
	nonce := make([]byte, v.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	out := append([]byte{version}, nonce...)
	return v.aead.Seal(out, nonce, plaintext, []byte(aad)), nil
}

// ErrDecrypt is returned for any failure to open a ciphertext.
var ErrDecrypt = errors.New("vault: cannot decrypt")

// Open decrypts ciphertext produced by Seal with the same aad.
func (v *Vault) Open(ct []byte, aad string) ([]byte, error) {
	ns := v.aead.NonceSize()
	if len(ct) < 1+ns+v.aead.Overhead() || ct[0] != version {
		return nil, ErrDecrypt
	}
	pt, err := v.aead.Open(nil, ct[1:1+ns], ct[1+ns:], []byte(aad))
	if err != nil {
		return nil, ErrDecrypt
	}
	return pt, nil
}

// Rotate re-encrypts ct from old to next under the same aad.
func Rotate(old, next *Vault, ct []byte, aad string) ([]byte, error) {
	pt, err := old.Open(ct, aad)
	if err != nil {
		return nil, err
	}
	return next.Seal(pt, aad)
}

// The additional data each kind of sealed value is bound to. A value only opens under the name it was
// sealed for, so a row copied to another owner or column is useless. They live here because the code
// that seals them and the code that rotates the master key must agree.

// AADSecret is for a row of the secrets table in the instance or a user's scope.
func AADSecret(scope string, owner int64, name string) string {
	return fmt.Sprintf("%s:%d:%s", scope, owner, name)
}

// AADSigning is for a commit-signing key.
func AADSigning(owner int64) string { return fmt.Sprintf("signing:%d", owner) }

// AADTOTP is for an account's two-factor seed.
func AADTOTP(kind string, id int64) string { return fmt.Sprintf("totp:%s:%d", kind, id) }

// AADProvider is for a model provider's API key.
func AADProvider(name string) string { return "provider:" + name }

// AADShare is for the secret in a shared link.
func AADShare(id string) string { return "share:" + id }
