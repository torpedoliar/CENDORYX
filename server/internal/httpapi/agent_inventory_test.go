package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// Application inventory: the agent replaces its snapshot, the server validates the shape
// and bounds before touching the store (roadmap Fase 1).
func TestAgentInventoryReplacesTheSnapshot(t *testing.T) {
	ag := &fakeAgent{}
	h := New(Options{Enrollment: &fakeDevice{}, Agent: ag, Now: time.Now})
	body := `{"apps":[{"package":"com.example.a","version_name":"1.0","version_code":10,"system":true,"label":"App A","launchable":true,"categories":["camera","browser"],"default_categories":["browser"]},` +
		`{"package":"com.example.b","version_name":"2.0","version_code":20,"system":false}]}`
	rr := agentDo(h, http.MethodPost, "/v1/agent/inventory", body, "cred")
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var out inventoryResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Stored != 2 || len(ag.apps) != 2 || ag.apps[0].Package != "com.example.a" || !ag.apps[0].System {
		t.Fatalf("stored=%d apps=%+v", out.Stored, ag.apps)
	}
	if ag.apps[0].Label != "App A" || ag.apps[0].Launchable == nil || !*ag.apps[0].Launchable || len(ag.apps[0].Categories) != 2 || len(ag.apps[0].DefaultCategories) != 1 {
		t.Fatalf("new metadata not parsed: %+v", ag.apps[0])
	}
	// Legacy agent payload omits launchable/categories -> Launchable stays nil, slices empty.
	if ag.apps[1].Launchable != nil || len(ag.apps[1].Categories) != 0 || len(ag.apps[1].DefaultCategories) != 0 {
		t.Fatalf("legacy compat failed: %+v", ag.apps[1])
	}

	// A blank/spacey package and oversized/invalid metadata are refused before the store.
	for _, bad := range []string{
		`{"apps":[{"package":" ","version_code":1}]}`,
		`{"apps":[{"package":"a b","version_code":1}]}`,
		`{"apps":[{"package":"` + strings.Repeat("x", 201) + `","version_code":1}]}`,
		`{"apps":[{"package":"ok","version_code":-1}]}`,
		`{"apps":[{"package":"com.a.b","label":"` + strings.Repeat("x", 201) + `"}]}`,
		`{"apps":[{"package":"com.a.b","categories":["invalid_cat"]}]}`,
		`{"apps":[{"package":"com.a.b","categories":["camera"],"default_categories":["browser"]}]}`,
	} {
		if rr := agentDo(h, http.MethodPost, "/v1/agent/inventory", bad, "cred"); rr.Code != http.StatusBadRequest {
			t.Fatalf("bad inventory accepted: %d %s", rr.Code, rr.Body.String())
		}
	}
	// More than 500 packages is a refusal, not a truncated snapshot.
	var many strings.Builder
	many.WriteString(`{"apps":[`)
	for i := 0; i < 501; i++ {
		if i > 0 {
			many.WriteString(",")
		}
		many.WriteString(`{"package":"com.example.p` + strings.Repeat("0", 3) + `","version_code":1}`)
	}
	many.WriteString(`]}`)
	if rr := agentDo(h, http.MethodPost, "/v1/agent/inventory", many.String(), "cred"); rr.Code != http.StatusBadRequest {
		t.Fatalf("oversize inventory accepted: %d", rr.Code)
	}
}

func TestListDeviceAppsIncludesCategoriesAndReportedAt(t *testing.T) {
	now := time.Date(2026, 12, 2, 9, 15, 30, 0, time.UTC)
	launch := true
	ag := &fakeAgent{apps: []store.AppInfo{{
		Package:           "com.android.chrome",
		VersionName:       "131.0",
		VersionCode:       1310,
		System:            false,
		Label:             "Chrome",
		Launchable:        &launch,
		Categories:        []string{"browser"},
		DefaultCategories: []string{"browser"},
		ReportedAt:        now,
	}}}
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	fa := newFakeAuth(t, testPassword, secret, "viewer")
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "viewer@example.com", Role: "viewer", ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: &fakeReader{}, Agent: ag, Now: time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	if login.Code != http.StatusOK {
		t.Fatalf("login=%d", login.Code)
	}
	rr := do(h, login.Result().Cookies()[0], "GET", "/v1/devices/00000000-0000-0000-0000-0000000000d1/apps", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("list apps = %d %s", rr.Code, rr.Body.String())
	}
	var resp appsResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.ReportedAt != "2026-12-02T09:15:30Z" || resp.Count != 1 || len(resp.Apps) != 1 {
		t.Fatalf("resp = %+v", resp)
	}
	if resp.Apps[0].Label != "Chrome" || resp.Apps[0].Launchable == nil || !*resp.Apps[0].Launchable || len(resp.Apps[0].Categories) != 1 {
		t.Fatalf("app = %+v", resp.Apps[0])
	}
}
