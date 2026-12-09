package main

import (
	"context"
	"errors"
	"testing"
)

type readyFlag bool

func (r readyFlag) Ready() bool { return bool(r) }

func TestReadinessNeedsJWKSAndStore(t *testing.T) {
	ok := func(context.Context) error { return nil }
	down := func(context.Context) error { return errors.New("down") }
	if err := readiness(readyFlag(true), ok)(context.Background()); err != nil {
		t.Fatalf("ready: %v", err)
	}
	if err := readiness(readyFlag(false), ok)(context.Background()); err == nil {
		t.Fatal("ready without the JWKS")
	}
	if err := readiness(readyFlag(true), down)(context.Background()); err == nil {
		t.Fatal("ready without the store")
	}
}

func TestUnknownCommand(t *testing.T) {
	if err := run([]string{"borrar-todo"}); err == nil {
		t.Fatal("unknown command accepted")
	}
}
