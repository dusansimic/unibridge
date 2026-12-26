// SPDX-License-Identifier: BSD-2-Clause

// Package secretbox encrypts secrets for storage with a key that is kept in its own file.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The messages must not start with a name such as "secretbox:": the log would mask the rest of the line as a secret.
var (
	// ErrNoKey means that the key file is missing.
	ErrNoKey = errors.New("sealed values: the key file is missing")
	// ErrOpen means that a sealed value cannot be opened: the key is wrong or the data changed.
	ErrOpen = errors.New("sealed values: cannot open the sealed value: wrong key or changed data")
)

const (
	prefix  = "v1:"
	keySize = 32 // AES-256
)

// Box seals and opens values with AES-256-GCM. It is safe for concurrent use: it keeps no state, and it reads the key
// file at each call, so it never uses a key that is no longer on disk.
type Box struct {
	path string
}

// New returns a Box that keeps its key at keyPath. It does not read or write the file.
func New(keyPath string) *Box { return &Box{path: keyPath} }

// Seal encrypts plain. aad is not part of the result, and Open needs the same value. The first call creates the key file.
func (b *Box) Seal(aad string, plain []byte) (string, error) {
	aead, err := b.aead()
	if errors.Is(err, ErrNoKey) {
		if err := b.createKey(); err != nil {
			return "", err
		}
		aead, err = b.aead()
	}
	if err != nil {
		return "", err
	}
	// The nonce argument must be nil: the AEAD makes a random nonce and puts it before the data.
	sealed := aead.Seal(nil, nil, plain, []byte(aad)) //nolint:gosec // G407 is wrong here
	return prefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// Open decrypts a result of Seal. It never creates a key.
func (b *Box) Open(aad, sealed string) ([]byte, error) {
	aead, err := b.aead()
	if err != nil {
		return nil, err
	}
	enc, ok := strings.CutPrefix(sealed, prefix)
	if !ok {
		return nil, ErrOpen
	}
	data, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return nil, ErrOpen
	}
	plain, err := aead.Open(nil, nil, data, []byte(aad))
	if err != nil {
		return nil, ErrOpen
	}
	return plain, nil
}

// aead reads the key file. A file with a wrong content is an error, and it is never replaced.
func (b *Box) aead() (cipher.AEAD, error) {
	data, err := os.ReadFile(b.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrNoKey, b.path)
	}
	if err != nil {
		return nil, fmt.Errorf("sealed values: read the key file: %w", err)
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(key) != keySize {
		return nil, fmt.Errorf("sealed values: the key file %s is damaged: it must hold %d bytes in base64", b.path, keySize)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("sealed values: %w", err)
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, fmt.Errorf("sealed values: %w", err)
	}
	return aead, nil
}

// createKey makes a new key file. It writes a temporary file and then links it to the final name, so a crash cannot
// leave a half key, and a key that exists is never replaced.
func (b *Box) createKey() (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("sealed values: create the key file: %w", err)
		}
	}()
	key := make([]byte, keySize)
	_, _ = rand.Read(key) // never fails
	dir := filepath.Dir(b.path)
	tmp, err := os.CreateTemp(dir, filepath.Base(b.path)+".tmp-*") // O_EXCL, mode 0600
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	defer func() { _ = tmp.Close() }() // for the error returns
	if err := tmp.Chmod(0o600); err != nil {
		return err
	}
	if _, err := tmp.WriteString(base64.StdEncoding.EncodeToString(key) + "\n"); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// Another writer can be faster. Then its key is the key.
	if err := os.Link(tmp.Name(), b.path); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return syncDir(dir)
}

func syncDir(dir string) error {
	d, err := os.Open(dir) //nolint:gosec // the directory of the key file
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return d.Sync()
}
