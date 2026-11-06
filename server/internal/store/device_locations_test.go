package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

// T10 read side: fixes uploaded by the agent must come back, newest first, with the
// accuracy the device reported and nothing invented for the ones it did not.
func TestListDeviceLocations(t *testing.T) {
	url := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migrator := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if url == "" || migrator == "" {
		t.Skip("database URLs not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	pApp, err := Open(ctx, url)
	if err != nil {
		t.Fatalf("open app role: %v", err)
	}
	defer pApp.Close()
	pMig, err := Open(ctx, migrator)
	if err != nil {
		t.Fatalf("open migrator: %v", err)
	}
	defer pMig.Close()

	const tenant = "00000000-0000-0000-0000-000000000011"
	const group = "00000000-0000-0000-0000-000000000031"
	now := time.Now().UTC()
	suffix := now.UnixNano()
	serial := fmt.Sprintf("LOC-%d", suffix)
	cleanup := func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, `DELETE FROM device_event WHERE device_id IN (SELECT id FROM device WHERE serial_number = $1)`, serial)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE serial_number = $1", serial)
	}
	cleanup()
	defer cleanup()

	var deviceID string
	if err := pMig.pool.QueryRow(ctx, `INSERT INTO device (id, tenant_id, site_id, group_id, platform, serial_number, enrolled_at, last_seen_at, device_key)
		VALUES (gen_random_uuid(), $1::uuid, '00000000-0000-0000-0000-000000000021'::uuid, $2::uuid, 'android', $3, now(), now(), $4) RETURNING id::text`,
		tenant, group, serial, "loc:"+fmt.Sprint(suffix)).Scan(&deviceID); err != nil {
		t.Fatalf("seed device: %v", err)
	}

	// Three fixes, uploaded in order, each with its own timestamp so "newest first" is
	// observable. The middle one carries an accuracy, the others do not.
	fixes := []struct {
		lat, lng float64
		acc      *float64
		at       time.Time
	}{
		{-6.23827, 107.0, nil, now.Add(-30 * time.Minute)},
		{-6.24000, 107.01, floatPtr(12.5), now.Add(-20 * time.Minute)},
		{-6.24100, 107.02, nil, now.Add(-10 * time.Minute)},
	}
	for i, f := range fixes {
		payload := fmt.Sprintf(`{"lat":%v,"lng":%v`, f.lat, f.lng)
		if f.acc != nil {
			payload += fmt.Sprintf(`,"accuracy_m":%v`, *f.acc)
		}
		payload += "}"
		ev := []AgentEvent{{ClientEventID: newGeoUUID(), Kind: "location", Sequence: nextGeoSeq(&suffix), Payload: json.RawMessage(payload), OccurredAt: f.at}}
		if _, _, err := pApp.UploadEvents(ctx, tenant, deviceID, ev, now); err != nil {
			t.Fatalf("upload fix %d: %v", i, err)
		}
	}

	got, err := pApp.ListDeviceLocations(ctx, tenant, deviceID, 200)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("want 3 fixes, got %d", len(got))
	}
	if !got[0].OccurredAt.After(got[2].OccurredAt) {
		t.Fatalf("newest first violated: %v before %v", got[0].OccurredAt, got[2].OccurredAt)
	}
	if got[0].Lat != -6.241 || got[0].Lng != 107.02 {
		t.Fatalf("newest fix mismatch: %+v", got[0])
	}
	if got[1].AccuracyM == nil || *got[1].AccuracyM != 12.5 {
		t.Fatalf("accuracy not round-tripped: %+v", got[1])
	}
	if got[0].AccuracyM != nil || got[2].AccuracyM != nil {
		t.Fatalf("accuracy invented for a fix that had none: %+v / %+v", got[0], got[2])
	}

	limited, err := pApp.ListDeviceLocations(ctx, tenant, deviceID, 2)
	if err != nil {
		t.Fatalf("list limited: %v", err)
	}
	if len(limited) != 2 || limited[0].Lat != -6.241 {
		t.Fatalf("limit must keep the newest fixes: %+v", limited)
	}

	if _, err := pApp.ListDeviceLocations(ctx, tenant, "not-a-uuid", 200); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("non-uuid device must be not-found, got %v", err)
	}

	// A device of another tenant is invisible under RLS: empty list, never a leak.
	foreign, err := pApp.ListDeviceLocations(ctx, "00000000-0000-0000-0000-0000000000aa", deviceID, 200)
	if err != nil {
		t.Fatalf("foreign tenant list: %v", err)
	}
	if len(foreign) != 0 {
		t.Fatalf("foreign tenant saw %d fixes", len(foreign))
	}
}

func floatPtr(v float64) *float64 { return &v }
