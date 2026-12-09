// Package keyring encrypts the Multica credentials and computes HMACs (design §6.2).
//
// Encryption: AES-256-GCM with a random 12-byte nonce. The ciphertext is
// nonce || sealed. The associated data (AAD) binds a ciphertext to one row
// (Keycloak issuer and subject), to one key ID and to one column: a ciphertext
// copied to another row or to another column does not decrypt.
//
// The keyring holds one or more keys, each with an ID. It encrypts with the
// active key and decrypts with the key of the row. This allows key rotation.
//
// Errors never contain key material or plaintext.
package keyring

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// KeySize is the size of every key: AES-256 and the HMAC keys.
const KeySize = 32

// File names inside the keys directory.
const (
	FileEncryptionKeys      = "encryption_keys"
	FileConfirmationHMACKey = "confirmation_hmac_key"
	FileEmailHMACKey        = "email_hmac_key"
)

var (
	// ErrUnknownKey means that the keyring does not have the key ID of the ciphertext.
	ErrUnknownKey = errors.New("keyring: unknown key ID")
	// ErrDecrypt means that the ciphertext does not decrypt with this key and AAD.
	ErrDecrypt = errors.New("keyring: ciphertext does not decrypt")
)

var keyIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// AAD identifies where a ciphertext is stored.
type AAD struct {
	Issuer  string // Keycloak issuer of the row
	Subject string // Keycloak subject of the row
	Column  string // column name
}

// encode returns the AAD bytes: a version prefix and each field with a
// big-endian uint32 length prefix.
func (a AAD) encode(keyID string) []byte {
	var b bytes.Buffer
	b.WriteString("multica-mcp/v1")
	for _, f := range []string{a.Issuer, a.Subject, keyID, a.Column} {
		_ = binary.Write(&b, binary.BigEndian, uint32(len(f)))
		b.WriteString(f)
	}
	return b.Bytes()
}

// Keyring holds the encryption keys.
type Keyring struct {
	active string
	aeads  map[string]cipher.AEAD
	raw    [][]byte // to check that the HMAC keys are different
}

type keyringFile struct {
	Active string            `json:"active"`
	Keys   map[string]string `json:"keys"`
}

// ParseKeyring reads the JSON {"active":"<id>","keys":{"<id>":"<base64 of 32 bytes>"}}.
func ParseKeyring(data []byte) (*Keyring, error) {
	var f keyringFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, errors.New("keyring: encryption keys are not valid JSON")
	}
	if len(f.Keys) == 0 {
		return nil, errors.New("keyring: no encryption keys")
	}
	kr := &Keyring{active: f.Active, aeads: make(map[string]cipher.AEAD, len(f.Keys))}
	for id, b64 := range f.Keys {
		if !keyIDPattern.MatchString(id) {
			return nil, errors.New("keyring: a key ID has characters that are not allowed (use A-Z, a-z, 0-9, '.', '_', '-')")
		}
		raw, err := decodeKey(b64)
		if err != nil {
			return nil, fmt.Errorf("keyring: key %q: %w", id, err)
		}
		block, err := aes.NewCipher(raw)
		if err != nil {
			return nil, fmt.Errorf("keyring: key %q: not a valid AES key", id)
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return nil, fmt.Errorf("keyring: key %q: GCM not available", id)
		}
		kr.aeads[id] = aead
		kr.raw = append(kr.raw, raw)
	}
	if _, ok := kr.aeads[f.Active]; !ok {
		return nil, errors.New("keyring: the active key ID is not in the keys")
	}
	return kr, nil
}

func decodeKey(b64 string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return nil, errors.New("not valid base64")
	}
	if len(raw) != KeySize {
		return nil, fmt.Errorf("must have %d bytes, has %d", KeySize, len(raw))
	}
	return raw, nil
}

// ActiveID returns the ID of the key that Seal uses.
func (k *Keyring) ActiveID() string { return k.active }

// Has reports whether the keyring has the key ID.
func (k *Keyring) Has(keyID string) bool { _, ok := k.aeads[keyID]; return ok }

// Seal encrypts plaintext with the active key.
func (k *Keyring) Seal(aad AAD, plaintext []byte) (keyID string, ciphertext []byte, err error) {
	aead := k.aeads[k.active]
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", nil, errors.New("keyring: no random nonce")
	}
	return k.active, aead.Seal(nonce, nonce, plaintext, aad.encode(k.active)), nil
}

// Open decrypts a ciphertext made by Seal with keyID and the same AAD.
func (k *Keyring) Open(keyID string, aad AAD, ciphertext []byte) ([]byte, error) {
	aead, ok := k.aeads[keyID]
	if !ok {
		return nil, ErrUnknownKey
	}
	n := aead.NonceSize()
	if len(ciphertext) < n+aead.Overhead() {
		return nil, ErrDecrypt
	}
	pt, err := aead.Open(nil, ciphertext[:n], ciphertext[n:], aad.encode(keyID))
	if err != nil {
		return nil, ErrDecrypt
	}
	return pt, nil
}

// MAC computes HMAC-SHA256 with one key.
type MAC struct{ key []byte }

// NewMAC returns a MAC with a base64 key of 32 bytes.
func NewMAC(b64 string) (*MAC, error) {
	raw, err := decodeKey(b64)
	if err != nil {
		return nil, fmt.Errorf("keyring: HMAC key %w", err)
	}
	return &MAC{key: raw}, nil
}

// Sum returns the HMAC of s.
func (m *MAC) Sum(s string) []byte {
	h := hmac.New(sha256.New, m.key)
	h.Write([]byte(s))
	return h.Sum(nil)
}

// Equal reports whether sum is the HMAC of s, in constant time.
func (m *MAC) Equal(s string, sum []byte) bool { return hmac.Equal(m.Sum(s), sum) }

// NormalizeEmail returns the email in the form used for the HMAC.
func NormalizeEmail(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// LoadDir reads the three key files from dir.
// The HMAC keys must be different from each other and from every encryption key.
func LoadDir(dir string) (kr *Keyring, emailMAC, confirmationMAC *MAC, err error) {
	read := func(name string) (string, error) {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return "", fmt.Errorf("keyring: cannot read %s in %s", name, dir)
		}
		return strings.TrimSpace(string(b)), nil
	}
	enc, err := read(FileEncryptionKeys)
	if err != nil {
		return nil, nil, nil, err
	}
	if kr, err = ParseKeyring([]byte(enc)); err != nil {
		return nil, nil, nil, err
	}
	macs := make([]*MAC, 2)
	for i, name := range []string{FileEmailHMACKey, FileConfirmationHMACKey} {
		v, err := read(name)
		if err != nil {
			return nil, nil, nil, err
		}
		if macs[i], err = NewMAC(v); err != nil {
			return nil, nil, nil, fmt.Errorf("%s: %w", name, err)
		}
		for _, raw := range kr.raw {
			if hmac.Equal(raw, macs[i].key) {
				return nil, nil, nil, fmt.Errorf("keyring: %s must be different from the encryption keys", name)
			}
		}
	}
	if hmac.Equal(macs[0].key, macs[1].key) {
		return nil, nil, nil, errors.New("keyring: the two HMAC keys must be different")
	}
	return kr, macs[0], macs[1], nil
}
