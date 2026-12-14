package keyring

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func key(b byte) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32)) }

func testRing(t *testing.T, active string, keys map[string]string) *Keyring {
	t.Helper()
	var parts []string
	for id, k := range keys {
		parts = append(parts, `"`+id+`":"`+k+`"`)
	}
	kr, err := ParseKeyring([]byte(`{"active":"` + active + `","keys":{` + strings.Join(parts, ",") + `}}`))
	if err != nil {
		t.Fatal(err)
	}
	return kr
}

var aad = AAD{Issuer: "https://idp/realms/x", Subject: "sub-1", Column: "pat"}

func TestSealOpenRoundTrip(t *testing.T) {
	kr := testRing(t, "k1", map[string]string{"k1": key(1)})
	id, ct, err := kr.Seal(aad, []byte("mul_secret"))
	if err != nil || id != "k1" {
		t.Fatalf("seal: %v %q", err, id)
	}
	if bytes.Contains(ct, []byte("mul_secret")) {
		t.Fatal("ciphertext contains the plaintext")
	}
	pt, err := kr.Open(id, aad, ct)
	if err != nil || string(pt) != "mul_secret" {
		t.Fatalf("open: %v %q", err, pt)
	}
}

func TestOpenFailsInOtherRow(t *testing.T) {
	kr := testRing(t, "k1", map[string]string{"k1": key(1)})
	id, ct, _ := kr.Seal(aad, []byte("x"))
	other := aad
	other.Subject = "sub-2"
	if _, err := kr.Open(id, other, ct); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("err = %v", err)
	}
	other = aad
	other.Issuer = "https://idp/realms/y"
	if _, err := kr.Open(id, other, ct); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("err = %v", err)
	}
}

func TestOpenFailsInOtherColumn(t *testing.T) {
	kr := testRing(t, "k1", map[string]string{"k1": key(1)})
	id, ct, _ := kr.Seal(aad, []byte("x"))
	other := aad
	other.Column = "pat_id"
	if _, err := kr.Open(id, other, ct); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("err = %v", err)
	}
}

func TestOpenFailsWithOtherKeyID(t *testing.T) {
	// Same key material under two ids: the key id is part of the AAD.
	kr := testRing(t, "k1", map[string]string{"k1": key(1), "k2": key(1)})
	_, ct, _ := kr.Seal(aad, []byte("x"))
	if _, err := kr.Open("k2", aad, ct); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("err = %v", err)
	}
}

func TestNonceIsRandom(t *testing.T) {
	kr := testRing(t, "k1", map[string]string{"k1": key(1)})
	_, a, _ := kr.Seal(aad, []byte("x"))
	_, b, _ := kr.Seal(aad, []byte("x"))
	if bytes.Equal(a, b) {
		t.Fatal("two seals gave the same ciphertext")
	}
}

func TestOpenUnknownKey(t *testing.T) {
	kr := testRing(t, "k1", map[string]string{"k1": key(1)})
	if _, err := kr.Open("old", aad, []byte("0123456789012345678901234567890")); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("err = %v", err)
	}
	if kr.Has("old") || !kr.Has("k1") || kr.ActiveID() != "k1" {
		t.Fatal("Has/ActiveID")
	}
}

func TestOpenShortCiphertext(t *testing.T) {
	kr := testRing(t, "k1", map[string]string{"k1": key(1)})
	if _, err := kr.Open("k1", aad, []byte("short")); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("err = %v", err)
	}
}

func TestParseKeyringRejects(t *testing.T) {
	short := base64.StdEncoding.EncodeToString(make([]byte, 16))
	for name, in := range map[string]string{
		"empty":         ``,
		"empty object":  `{}`,
		"short key":     `{"active":"k1","keys":{"k1":"` + short + `"}}`,
		"no active":     `{"keys":{"k1":"` + key(1) + `"}}`,
		"active absent": `{"active":"k2","keys":{"k1":"` + key(1) + `"}}`,
		"bad id":        `{"active":"a|b","keys":{"a|b":"` + key(1) + `"}}`,
		"not base64":    `{"active":"k1","keys":{"k1":"%%%"}}`,
	} {
		if _, err := ParseKeyring([]byte(in)); err == nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), key(1)) {
			t.Errorf("%s: error contains the key", name)
		}
	}
}

func TestMACEqual(t *testing.T) {
	m, err := NewMAC(key(7))
	if err != nil {
		t.Fatal(err)
	}
	sum := m.Sum(NormalizeEmail("  Ana.Perez@Example.com "))
	if !m.Equal(NormalizeEmail("ana.perez@example.com"), sum) {
		t.Fatal("normalized emails differ")
	}
	if m.Equal(NormalizeEmail("otra@example.com"), sum) {
		t.Fatal("different emails are equal")
	}
	other, _ := NewMAC(key(8))
	if bytes.Equal(other.Sum("a"), m.Sum("a")) {
		t.Fatal("different keys give the same sum")
	}
	if _, err := NewMAC(base64.StdEncoding.EncodeToString(make([]byte, 16))); err == nil {
		t.Fatal("short HMAC key accepted")
	}
}

func TestLoadDir(t *testing.T) {
	dir := t.TempDir()
	write := func(name, v string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(v+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("encryption_keys", `{"active":"k1","keys":{"k1":"`+key(1)+`"}}`)
	write("email_hmac_key", key(2))
	if _, _, _, err := LoadDir(dir); err == nil || !strings.Contains(err.Error(), "confirmation_hmac_key") {
		t.Fatalf("missing file: err = %v", err)
	}
	write("confirmation_hmac_key", key(3))
	kr, email, conf, err := LoadDir(dir)
	if err != nil || kr.ActiveID() != "k1" || email == nil || conf == nil {
		t.Fatalf("LoadDir: %v", err)
	}
	if bytes.Equal(email.Sum("a"), conf.Sum("a")) {
		t.Fatal("email and confirmation MAC use the same key")
	}
	write("email_hmac_key", key(1))
	if _, _, _, err := LoadDir(dir); err == nil {
		t.Fatal("HMAC key equal to an encryption key accepted")
	}
}
