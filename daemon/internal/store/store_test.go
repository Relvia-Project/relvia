// SPDX-License-Identifier: GPL-3.0-or-later

package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func open(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "relvia.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

func TestSettings(t *testing.T) {
	s, path := open(t)
	ctx := context.Background()
	if _, ok, err := s.Setting(ctx, "a"); err != nil || ok {
		t.Fatalf("unset setting: ok=%v err=%v", ok, err)
	}
	if err := s.SetSetting(ctx, "a", "1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSetting(ctx, "a", "2"); err != nil {
		t.Fatal(err)
	}
	s.Close()

	// Reopening keeps data and doesn't re-run migrations.
	s2, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if v, ok, err := s2.Setting(ctx, "a"); err != nil || !ok || v != "2" {
		t.Fatalf("got %q ok=%v err=%v", v, ok, err)
	}
}

func TestControllers(t *testing.T) {
	s, _ := open(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)

	c := Controller{ID: "c1", Name: "Desktop", TokenHash: []byte{1, 2, 3}, CreatedAt: now}
	if err := s.AddController(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := s.AddController(ctx, c); err == nil {
		t.Fatal("duplicate ID accepted")
	}
	got, err := s.Controller(ctx, "c1")
	if err != nil || got.Name != "Desktop" || !got.CreatedAt.Equal(now) || !got.LastSeenAt.IsZero() {
		t.Fatalf("got %+v err=%v", got, err)
	}

	if err := s.TouchController(ctx, "c1", "192.0.2.1:5000", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := s.RenameController(ctx, "c1", "Gaming PC"); err != nil {
		t.Fatal(err)
	}
	list, err := s.Controllers(ctx)
	if err != nil || len(list) != 1 || list[0].Name != "Gaming PC" || list[0].LastAddr != "192.0.2.1:5000" {
		t.Fatalf("list %+v err=%v", list, err)
	}

	if err := s.DeleteController(ctx, "c1"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteController(ctx, "c1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	if _, err := s.Controller(ctx, "c1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("lookup after delete: %v", err)
	}
}
