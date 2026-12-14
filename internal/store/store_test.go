package store

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// openTest returns the store under test. The build tag "postgres" replaces it
// with a store on the Postgres of the PG* environment variables.
var openTest = func(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), DriverSQLite, filepath.Join(t.TempDir(), "links.db"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

var t0 = time.Date(2026, 12, 9, 10, 0, 0, 123456000, time.UTC)

func sample(sub string) Link {
	return Link{
		Issuer: "https://idp/realms/x", Subject: sub,
		EmailHMAC: []byte{1, 2, 3}, Status: StatusActive, MulticaUserID: "u-" + sub,
		PATCiphertext: []byte("ct-pat"), PATIDCiphertext: []byte("ct-id"), KeyID: "k1",
		PATExpiresAt: t0.Add(90 * 24 * time.Hour), DefaultWorkspaceID: "",
		CreatedAt: t0, UpdatedAt: t0, LastUsedAt: t0,
	}
}

func same(t *testing.T, got, want Link) {
	t.Helper()
	if got.Issuer != want.Issuer || got.Subject != want.Subject || !bytes.Equal(got.EmailHMAC, want.EmailHMAC) ||
		got.Status != want.Status || got.MulticaUserID != want.MulticaUserID ||
		!bytes.Equal(got.PATCiphertext, want.PATCiphertext) || !bytes.Equal(got.PATIDCiphertext, want.PATIDCiphertext) ||
		got.KeyID != want.KeyID || !got.PATExpiresAt.Equal(want.PATExpiresAt) ||
		got.DefaultWorkspaceID != want.DefaultWorkspaceID || !got.CreatedAt.Equal(want.CreatedAt) ||
		!got.UpdatedAt.Equal(want.UpdatedAt) || !got.LastUsedAt.Equal(want.LastUsedAt) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func TestGetMissing(t *testing.T) {
	s := openTest(t)
	if _, err := s.Get(context.Background(), "iss", "nobody"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestPutGet(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	a := sample("a")
	b := sample("b")
	b.PATExpiresAt = time.Time{} // no expiration
	b.DefaultWorkspaceID = "ws-1"
	for _, l := range []Link{a, b} {
		if err := s.Put(ctx, l); err != nil {
			t.Fatal(err)
		}
		got, err := s.Get(ctx, l.Issuer, l.Subject)
		if err != nil {
			t.Fatal(err)
		}
		same(t, got, l)
	}
}

func TestPutReplaceKeepsCreatedAt(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	a := sample("a")
	_ = s.Put(ctx, a)
	b := sample("a")
	b.CreatedAt = t0.Add(time.Hour)
	b.UpdatedAt = t0.Add(time.Hour)
	b.PATCiphertext = []byte("new")
	if err := s.Put(ctx, b); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, a.Issuer, a.Subject)
	b.CreatedAt = t0
	same(t, got, b)
}

func TestSetStatus(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	a := sample("a")
	_ = s.Put(ctx, a)
	if err := s.SetStatus(ctx, a.Issuer, a.Subject, StatusInvalid, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, a.Issuer, a.Subject)
	if got.Status != StatusInvalid || !got.UpdatedAt.Equal(t0.Add(time.Minute)) {
		t.Fatalf("got %+v", got)
	}
	if err := s.SetStatus(ctx, a.Issuer, "nobody", StatusInvalid, t0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestSetPATExpiry(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	a := sample("a")
	_ = s.Put(ctx, a)
	exp := t0.Add(200 * 24 * time.Hour)
	if err := s.SetPATExpiry(ctx, a.Issuer, a.Subject, exp, t0); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, a.Issuer, a.Subject)
	if !got.PATExpiresAt.Equal(exp) {
		t.Fatalf("got %v", got.PATExpiresAt)
	}
}

func TestTouch(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	a := sample("a")
	_ = s.Put(ctx, a)
	if err := s.Touch(ctx, a.Issuer, a.Subject, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Get(ctx, a.Issuer, a.Subject)
	if !got.LastUsedAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("got %v", got.LastUsedAt)
	}
}

func TestDelete(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	a := sample("a")
	_ = s.Put(ctx, a)
	if err := s.Delete(ctx, a.Issuer, a.Subject); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, a.Issuer, a.Subject); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestListStale(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	invalid := sample("invalid")
	invalid.Status = StatusInvalid
	old := sample("old")
	old.LastUsedAt = t0.Add(-91 * 24 * time.Hour)
	recent := sample("recent")
	for _, l := range []Link{invalid, old, recent} {
		_ = s.Put(ctx, l)
	}
	got, err := s.ListStale(ctx, t0.Add(-90*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	subs := map[string]bool{}
	for _, l := range got {
		subs[l.Subject] = true
	}
	if len(got) != 2 || !subs["invalid"] || !subs["old"] {
		t.Fatalf("got %v", subs)
	}
}

func TestListNotKeyAndRecrypt(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	a := sample("a")
	b := sample("b")
	b.KeyID = "k2"
	_ = s.Put(ctx, a)
	_ = s.Put(ctx, b)
	got, err := s.ListNotKey(ctx, "k2")
	if err != nil || len(got) != 1 || got[0].Subject != "a" {
		t.Fatalf("got %v %v", got, err)
	}
	if err := s.Recrypt(ctx, a, "k2", []byte("p2"), []byte("i2"), t0); err != nil {
		t.Fatal(err)
	}
	l, _ := s.Get(ctx, a.Issuer, a.Subject)
	if l.KeyID != "k2" || string(l.PATCiphertext) != "p2" || string(l.PATIDCiphertext) != "i2" {
		t.Fatalf("got %+v", l)
	}
	// A second recrypt from the old key ID finds no row: conflict.
	if err := s.Recrypt(ctx, a, "k3", nil, nil, t0); !errors.Is(err, ErrConflict) {
		t.Fatalf("err = %v", err)
	}
}

func TestMigrationsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "links.db")
	for range 2 {
		s, err := Open(context.Background(), DriverSQLite, path, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Ping(context.Background()); err != nil {
			t.Fatal(err)
		}
		s.Close()
	}
}

func TestConditionalWritesMatchTheRowVersion(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	old := sample("a")
	_ = s.Put(ctx, old)
	newer := sample("a")
	newer.PATIDCiphertext = []byte("ct-id-2")
	_ = s.Put(ctx, newer)
	if err := s.SetStatusIf(ctx, old, StatusInvalid, t0); !errors.Is(err, ErrConflict) {
		t.Fatalf("SetStatusIf on an old version: %v", err)
	}
	if err := s.DeleteIf(ctx, old); !errors.Is(err, ErrConflict) {
		t.Fatalf("DeleteIf on an old version: %v", err)
	}
	if l, _ := s.Get(ctx, old.Issuer, old.Subject); l.Status != StatusActive {
		t.Fatal("the newer row changed")
	}
	if err := s.SetStatusIf(ctx, newer, StatusInvalid, t0); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteIf(ctx, newer); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, old.Issuer, old.Subject); !errors.Is(err, ErrNotFound) {
		t.Fatal("not deleted")
	}
}

// Recrypt matches the row version, as the other
// conditional writes do. A link saved after the read (with the same key ID)
// is not overwritten.
func TestRecryptMatchesTheRowVersion(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	old := sample("a")
	_ = s.Put(ctx, old)
	newer := sample("a")
	newer.PATCiphertext = []byte("ct-pat-2")
	newer.PATIDCiphertext = []byte("ct-id-2")
	_ = s.Put(ctx, newer)
	err := s.Recrypt(ctx, old, "k2", []byte("p-old"), []byte("i-old"), t0)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("Recrypt on an old version: %v", err)
	}
	l, _ := s.Get(ctx, old.Issuer, old.Subject)
	if l.KeyID != newer.KeyID || string(l.PATCiphertext) != "ct-pat-2" || string(l.PATIDCiphertext) != "ct-id-2" {
		t.Fatalf("the newer row changed: %+v", l)
	}
}
