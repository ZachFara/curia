package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ZachFara/curia/internal/store"
)

func TestWebLoginIsSingleUseAndExpires(t *testing.T) {
	t.Parallel()
	s := open(t, dbPath(t))
	ctx := context.Background()
	if err := s.AddDevice(ctx, "mac", devHash(1), t0); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{devHash(10), devHash(11), devHash(12)} {
		if err := s.AddWebLogin(ctx, "mac", h, t0, t0.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	d, err := s.UseWebLogin(ctx, devHash(10), t0.Add(time.Second))
	if err != nil || d.Name != "mac" || d.TokenSHA256 != devHash(1) {
		t.Fatalf("first use = %+v, %v; want the device", d, err)
	}
	if _, err = s.UseWebLogin(ctx, devHash(10), t0.Add(2*time.Second)); !errors.Is(err, store.ErrBadToken) {
		t.Errorf("second use = %v, want ErrBadToken", err)
	}
	if _, err = s.UseWebLogin(ctx, devHash(11), t0.Add(time.Minute)); !errors.Is(err, store.ErrBadToken) {
		t.Errorf("use at expiry = %v, want ErrBadToken", err)
	}
	if _, err = s.UseWebLogin(ctx, devHash(99), t0); !errors.Is(err, store.ErrBadToken) {
		t.Errorf("unknown = %v, want ErrBadToken", err)
	}
	if _, err = s.DeleteDevice(ctx, "mac"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.UseWebLogin(ctx, devHash(12), t0); !errors.Is(err, store.ErrBadToken) {
		t.Errorf("revoked device = %v, want ErrBadToken", err)
	}
}
