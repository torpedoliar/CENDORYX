package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/store"
)

// Task 19: the heartbeat carries identity and network facts; each is validated at the trust
// boundary before it reaches the store.
func TestHeartbeatStoresNetworkInventory(t *testing.T) {
	ag := &fakeAgent{}
	h := New(Options{Enrollment: &fakeDevice{}, Agent: ag, Now: time.Now})
	rr := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", `{
		"imei":"356938035643809","meid":"A0000000000001",
		"wifi_mac":"AA:bb:cc:00:11:22","wifi_ssid":"Gudang-5G","ip_address":"10.20.30.40",
		"carrier":"Telkomsel","signal_dbm":-87}`, "cred")
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	got := ag.hb
	if got.IMEI == nil || *got.IMEI != "356938035643809" || got.MEID == nil || *got.MEID != "A0000000000001" {
		t.Fatalf("identity = %v/%v", got.IMEI, got.MEID)
	}
	if got.WifiMAC == nil || *got.WifiMAC != "aa:bb:cc:00:11:22" {
		t.Fatalf("wifi_mac must be stored lowercase, got %v", got.WifiMAC)
	}
	if got.WifiSSID == nil || *got.WifiSSID != "Gudang-5G" || got.IPAddress == nil || *got.IPAddress != "10.20.30.40" {
		t.Fatalf("network = %v/%v", got.WifiSSID, got.IPAddress)
	}
	if got.Carrier == nil || *got.Carrier != "Telkomsel" || got.SignalDBM == nil || *got.SignalDBM != -87 {
		t.Fatalf("radio = %v/%v", got.Carrier, got.SignalDBM)
	}
	for _, bad := range []string{
		`{"imei":"12345"}`, `{"imei":"35693803564380X"}`,
		`{"meid":"zz"}`,
		`{"wifi_mac":"not-a-mac"}`,
		`{"wifi_ssid":"` + strings.Repeat("s", 33) + `"}`,
		`{"ip_address":"999.1.1.1"}`,
		`{"carrier":"` + strings.Repeat("c", 65) + `"}`,
		`{"signal_dbm":-200}`, `{"signal_dbm":5}`,
	} {
		if rr := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", bad, "cred"); rr.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d, want 400", bad, rr.Code)
		}
	}
}

// SSID is unknowable without location permission; the agent sends "unknown" rather than a
// stale or fake name, and the server stores that marker verbatim.
func TestHeartbeatAcceptsUnknownSSID(t *testing.T) {
	ag := &fakeAgent{}
	h := New(Options{Enrollment: &fakeDevice{}, Agent: ag, Now: time.Now})
	if rr := agentDo(h, http.MethodPost, "/v1/agent/heartbeat", `{"wifi_ssid":"<unknown ssid>"}`, "cred"); rr.Code != http.StatusOK {
		t.Fatalf("status=%d", rr.Code)
	}
	if ag.hb.WifiSSID == nil || *ag.hb.WifiSSID != "<unknown ssid>" {
		t.Fatalf("ssid = %v", ag.hb.WifiSSID)
	}
}

// IMEI and MEID are hardware identifiers: only roles holding devices.manage see them, in
// the detail and in the list. Network facts are visible to every role that reads devices.
func TestDeviceIMEIHiddenWithoutDevicesManage(t *testing.T) {
	imei, meid, ssid := "356938035643809", "A0000000000001", "Gudang-5G"
	for _, tc := range []struct {
		role     string
		wantIMEI bool
	}{
		{"owner", true}, {"admin", true}, {"helpdesk", true},
		{"operator_manager", false}, {"viewer", false},
	} {
		t.Run(tc.role, func(t *testing.T) {
			dev := store.Device{ID: detailDeviceID, IMEI: &imei, MEID: &meid, WifiSSID: &ssid}
			f := &fakeDetailReader{fakeReader: &fakeReader{page: store.PageResult{Devices: []store.Device{dev}}}, device: dev}
			h, cookie := deviceDetailServer(t, f, tc.role)
			for _, path := range []string{"/v1/devices/" + detailDeviceID, "/v1/devices"} {
				req := httptest.NewRequest(http.MethodGet, path, nil)
				req.AddCookie(cookie)
				rr := httptest.NewRecorder()
				h.ServeHTTP(rr, req)
				if rr.Code != http.StatusOK {
					t.Fatalf("%s status=%d body=%s", path, rr.Code, rr.Body.String())
				}
				body := rr.Body.String()
				if !strings.Contains(body, ssid) {
					t.Fatalf("%s: network facts must be visible to every reader: %s", path, body)
				}
				for _, id := range []string{imei, meid} {
					if strings.Contains(body, id) != tc.wantIMEI {
						t.Fatalf("%s role %s: identifier %s visible=%v, want %v: %s", path, tc.role, id, !tc.wantIMEI, tc.wantIMEI, body)
					}
				}
			}
		})
	}
}

// Searching by IMEI would let a role without devices.manage confirm an identifier it may
// not read, so the store only matches IMEI/MEID when the caller holds the capability.
func TestDeviceSearchMatchesIMEIOnlyWithDevicesManage(t *testing.T) {
	for _, tc := range []struct {
		role string
		want bool
	}{{"helpdesk", true}, {"viewer", false}} {
		t.Run(tc.role, func(t *testing.T) {
			f := &fakeDetailReader{fakeReader: &fakeReader{}}
			h, cookie := deviceDetailServer(t, f, tc.role)
			req := httptest.NewRequest(http.MethodGet, "/v1/devices?q=356938", nil)
			req.AddCookie(cookie)
			rr := httptest.NewRecorder()
			h.ServeHTTP(rr, req)
			if rr.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
			}
			if f.gotFilter.Query != "356938" || f.gotFilter.MatchIdentifiers != tc.want {
				t.Fatalf("filter=%+v, want MatchIdentifiers=%v", f.gotFilter, tc.want)
			}
		})
	}
}
