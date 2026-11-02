package store

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestGetDeviceIsTenantScoped(t *testing.T) {
	url, migrator := os.Getenv("CENDORYX_TEST_DATABASE_URL"), os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	p, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	const id = "00000000-0000-0000-0000-000000000100"
	d, err := p.GetDevice(ctx, "00000000-0000-0000-0000-000000000011", id)
	if err != nil {
		t.Fatalf("tenant A get: %v", err)
	}
	if d.ID != id || d.SerialNumber == nil || d.ConnectionState == "" {
		t.Fatalf("incomplete read model: %+v", d)
	}
	if _, err := p.GetDevice(ctx, "00000000-0000-0000-0000-000000000012", id); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("tenant B err=%v, want not found", err)
	}
	if _, err := p.GetDevice(ctx, "00000000-0000-0000-0000-000000000011", "short"); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("malformed id err=%v, want not found", err)
	}
}
