package store

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// Task 19: identity and network facts land through the heartbeat as the least-privilege
// role, survive a heartbeat that does not report them, and are searchable — IMEI/MEID only
// when the caller is allowed to read identifiers.
func TestNetworkInventoryHeartbeatAndSearch(t *testing.T) {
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

	const tenantA = "00000000-0000-0000-0000-000000000011"
	const groupA = "00000000-0000-0000-0000-000000000031"
	suffix := time.Now().UnixNano()
	serial := fmt.Sprintf("NETINV-%d", suffix)
	// 15 digits, unique per run so a leftover row from another test cannot satisfy a search.
	// Reversed digits keep the IMEI from being a substring of the serial (both come from
	// suffix), or the serial column would satisfy the "hidden identifier" search below.
	digits := []byte(fmt.Sprintf("%013d", suffix%10_000_000_000_000))
	for i, j := 0, len(digits)-1; i < j; i, j = i+1, j-1 {
		digits[i], digits[j] = digits[j], digits[i]
	}
	imei := "35" + string(digits)
	if strings.Contains(serial, imei[3:12]) {
		t.Fatalf("fixture collision: serial %s contains IMEI substring", serial)
	}
	mac := fmt.Sprintf("02:00:00:%02x:%02x:%02x", byte(suffix>>16), byte(suffix>>8), byte(suffix))
	now := time.Now().UTC()
	actor := AuditActor{Kind: "cli", Identifier: fmt.Sprintf("netinv-test-%d", suffix)}
	cleanup := func() {
		bg := context.Background()
		_, _ = pMig.pool.Exec(bg, "DELETE FROM device WHERE serial_number = $1", serial)
		_, _ = pMig.pool.Exec(bg, "DELETE FROM audit_event WHERE actor_identifier = $1", actor.Identifier)
	}
	cleanup()
	defer cleanup()

	raw, _, err := newDeviceCredential()
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	if _, err := pApp.IssueEnrollmentToken(ctx, tenantA, IssueEnrollment{
		GroupID: groupA, ServerAddress: "https://mdm.example", TokenHash: HashEnrollmentToken(raw),
		ExpiresAt: now.Add(time.Hour), MaxUses: 1,
	}, now, actor); err != nil {
		t.Fatalf("issue: %v", err)
	}
	enrolled, err := pApp.EnrollDevice(ctx, raw, EnrollmentRequest{
		DeviceKey: fmt.Sprintf("netinv:%d", suffix), Platform: "android", SerialNumber: serial,
	}, now)
	if err != nil {
		t.Fatalf("enroll: %v", err)
	}
	deviceID := enrolled.DeviceID

	meid, ssid, ip, carrier, signal := "A0000000000001", "Gudang-5G", "10.20.30.40", "Telkomsel", -87
	if err := pApp.RecordHeartbeat(ctx, tenantA, deviceID, Heartbeat{
		IMEI: &imei, MEID: &meid, WifiMAC: &mac, WifiSSID: &ssid, IPAddress: &ip, Carrier: &carrier, SignalDBM: &signal,
	}, now); err != nil {
		t.Fatalf("heartbeat: %v (a missing UPDATE grant on the network columns fails here)", err)
	}
	d, err := pApp.GetDevice(ctx, tenantA, deviceID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if d.IMEI == nil || *d.IMEI != imei || d.MEID == nil || *d.MEID != meid || d.WifiMAC == nil || *d.WifiMAC != mac {
		t.Fatalf("identity = %v/%v/%v", d.IMEI, d.MEID, d.WifiMAC)
	}
	if d.WifiSSID == nil || *d.WifiSSID != ssid || d.IPAddress == nil || *d.IPAddress != ip ||
		d.Carrier == nil || *d.Carrier != carrier || d.SignalDBM == nil || *d.SignalDBM != signal {
		t.Fatalf("network = %v/%v/%v/%v", d.WifiSSID, d.IPAddress, d.Carrier, d.SignalDBM)
	}

	// An older agent that reports none of these must not erase them.
	if err := pApp.RecordHeartbeat(ctx, tenantA, deviceID, Heartbeat{}, now); err != nil {
		t.Fatalf("bare heartbeat: %v", err)
	}
	if d2, err := pApp.GetDevice(ctx, tenantA, deviceID); err != nil || d2.IMEI == nil || *d2.IMEI != imei || d2.WifiSSID == nil {
		t.Fatalf("bare heartbeat erased network inventory: %+v (%v)", d2, err)
	}

	search := func(q string, identifiers bool) []Device {
		t.Helper()
		page, err := pApp.ListDevices(ctx, tenantA, Filter{Query: q, MatchIdentifiers: identifiers}, 100, "")
		if err != nil {
			t.Fatalf("search %q: %v", q, err)
		}
		return page.Devices
	}
	contains := func(ds []Device) *Device {
		for i := range ds {
			if ds[i].ID == deviceID {
				return &ds[i]
			}
		}
		return nil
	}
	if found := contains(search(imei[3:12], true)); found == nil {
		t.Fatal("IMEI substring search did not find the device")
	} else if found.IMEI == nil || found.WifiSSID == nil {
		t.Fatalf("list row must carry the network inventory columns: %+v", found)
	}
	if contains(search(imei[3:12], false)) != nil {
		t.Fatal("IMEI search matched for a caller not allowed to read identifiers")
	}
	if contains(search(mac[6:], false)) == nil {
		t.Fatal("MAC search must work for every reader")
	}
	if contains(search("02:00:00:ZZ", true)) != nil {
		t.Fatal("unrelated term matched")
	}
}
