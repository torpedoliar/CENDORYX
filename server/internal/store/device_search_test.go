package store

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// The device list searches serial, model and id as a case-insensitive substring, and a
// wildcard the user typed is literal ("50%" is not "50 then anything").
func TestListDevicesSearch(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pApp, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pApp.Close()
	pMig, err := Open(ctx, migrator)
	if err != nil {
		t.Fatal(err)
	}
	defer pMig.Close()

	const tenant = "00000000-0000-0000-0000-000000000011"
	const group = "00000000-0000-0000-0000-000000000031"
	tag := fmt.Sprintf("srch%d", time.Now().UnixNano())
	serials := []string{tag + "-alpha", tag + "-50%", tag + "-500"}
	for _, s := range serials {
		if _, err := pMig.pool.Exec(ctx, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number, model)
			SELECT gen_random_uuid(), tenant_id, site_id, id, 'android', $2, 'TC22' FROM device_group WHERE id = $1::uuid`, group, s); err != nil {
			t.Fatalf("seed %s: %v", s, err)
		}
	}
	defer func() {
		_, _ = pMig.pool.Exec(context.Background(), "DELETE FROM device WHERE serial_number LIKE $1", tag+"%")
	}()

	find := func(q string) []string {
		t.Helper()
		page, err := pApp.ListDevices(ctx, tenant, Filter{Query: q}, 100, "")
		if err != nil {
			t.Fatalf("list q=%q: %v", q, err)
		}
		var out []string
		for _, d := range page.Devices {
			if d.SerialNumber != nil {
				out = append(out, *d.SerialNumber)
			}
		}
		return out
	}
	if got := find(tag); len(got) != 3 {
		t.Fatalf("search by the shared tag = %v, want all 3", got)
	}
	if got := find(tag[:4] + tag[4:] + "-ALPHA"); len(got) != 1 || got[0] != tag+"-alpha" {
		t.Fatalf("case-insensitive search = %v, want the alpha device", got)
	}
	if got := find(tag + "-50%"); len(got) != 1 || got[0] != tag+"-50%" {
		t.Fatalf("a typed %% must be literal: got %v, want only %s-50%%", got, tag)
	}
	if got := find(tag + "-5_0"); len(got) != 0 {
		t.Fatalf("a typed _ must be literal: got %v, want none", got)
	}
}
