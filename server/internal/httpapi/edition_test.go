package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/jackc/pgx/v5/pgxpool"
)

const editionOrigin = "http://localhost:5173"

type editionClient struct {
	t      *testing.T
	h      http.Handler
	cookie *http.Cookie
}

func (c editionClient) do(method, path, body string) *httptest.ResponseRecorder {
	return doCmd(c.h, []*http.Cookie{c.cookie}, cmdReq{method: method, path: path, origin: editionOrigin, body: body})
}

// want fails unless the call answered code; a 403 must also be the edition refusal, so a
// permission error can never pass for a locked feature.
func (c editionClient) want(code int, method, path, body string) []byte {
	c.t.Helper()
	rr := c.do(method, path, body)
	if rr.Code != code {
		c.t.Fatalf("%s %s = %d %s, want %d", method, path, rr.Code, rr.Body.String(), code)
	}
	if code == http.StatusForbidden && !strings.Contains(rr.Body.String(), "edition does not include") {
		c.t.Fatalf("%s %s refused without the edition reason: %s", method, path, rr.Body.String())
	}
	return rr.Body.Bytes()
}

// draft saves rules on top of the current revision.
func (c editionClient) draft(code int, policyID, rules string) {
	c.t.Helper()
	c.want(code, "PUT", "/v1/policies/"+policyID+"/draft", fmt.Sprintf(`{"revision":%d,"rules":%s}`, c.revision(policyID), rules))
}

func (c editionClient) publish(code int, policyID string) {
	c.t.Helper()
	c.want(code, "POST", "/v1/policies/"+policyID+"/publish", fmt.Sprintf(`{"revision":%d}`, c.revision(policyID)))
}

func (c editionClient) revision(policyID string) int64 {
	c.t.Helper()
	var p policyDTO
	_ = json.Unmarshal(c.want(200, "GET", "/v1/policies/"+policyID, ""), &p)
	return p.Revision
}

// group creates a group and returns it with the id of the policy made for it.
func (c editionClient) group(siteID, name, mode string) (string, string) {
	c.t.Helper()
	var g groupDTO
	_ = json.Unmarshal(c.want(201, "POST", "/v1/groups", fmt.Sprintf(`{"site_id":%q,"name":%q,"device_mode":%q}`, siteID, name, mode)), &g)
	token := ""
	for {
		var list listPoliciesResponse
		_ = json.Unmarshal(c.want(200, "GET", "/v1/policies?page_size=100&page_token="+token, ""), &list)
		for _, p := range list.Policies {
			if p.GroupID == g.ID {
				return g.ID, p.ID
			}
		}
		if token = list.NextPageToken; token == "" {
			c.t.Fatalf("no policy for group %s", g.ID)
		}
	}
}

const (
	ruleCamera = `"camera":{"disabled":true}`
	ruleMulti  = `"kiosk":{"allowlist":["id.cendoryx.agent","com.example.a","com.example.b"],"layout":{"mode":"multi","columns":3}}`
	ruleWeb    = `"web_filter":{"mode":"blocklist","domains":["example.com"]}`
	ruleGPS    = `"location":{"mode":"on"}`
	ruleOEM    = `"oem_config":{"package":"com.zebra.oemconfig.common","restrictions":{"scan":true}}`
)

// Each Professional feature, on every edition, against PostgreSQL (docs/editions.md).
func TestEditionLocksWithPostgres(t *testing.T) {
	appURL := os.Getenv("CENDORYX_TEST_DATABASE_URL")
	migURL := os.Getenv("CENDORYX_TEST_MIGRATOR_URL")
	if appURL == "" || migURL == "" {
		t.Skip("CENDORYX_TEST_DATABASE_URL and CENDORYX_TEST_MIGRATOR_URL must both be set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	pApp, err := store.Open(ctx, appURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pApp.Close()
	mig, err := pgxpool.New(ctx, migURL)
	if err != nil {
		t.Fatal(err)
	}
	defer mig.Close()

	const tenant = "00000000-0000-0000-0000-000000000011"
	const password = "edition-test-password-1234"
	suffix := time.Now().UnixNano()
	email := fmt.Sprintf("edition-%d@example.com", suffix)
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	var siteID string
	if _, err := mig.Exec(ctx, `INSERT INTO admin_user (id, tenant_id, email, display_name, password_hash, totp_secret, role)
		VALUES (gen_random_uuid(), $1, $2, 'Edition Owner', $3, NULL, 'owner')`, tenant, email, hash); err != nil {
		t.Fatal(err)
	}
	if err := mig.QueryRow(ctx, `INSERT INTO site (id, tenant_id, name, time_zone) VALUES (gen_random_uuid(), $1, $2, 'Asia/Jakarta') RETURNING id::text`,
		tenant, fmt.Sprintf("edition-%d", suffix)).Scan(&siteID); err != nil {
		t.Fatal(err)
	}
	// Rows stay behind: this runs on a disposable test database.

	as := func(edition string) editionClient {
		t.Helper()
		lic := &fakeLicenseStore{}
		pub, rec := enterpriseLicense(edition)
		if edition != "" { // "" is an installation that never had a license
			lic.rec = &rec
		}
		h := New(Options{
			Auth: pApp, Devices: pApp, Taxonomy: pApp, Org: pApp, Policies: pApp, Enrollment: pApp,
			Agent: pApp, AgentPolicy: pApp, TenantID: tenant, License: lic, LicenseKey: pub,
			AllowedOrigins: []string{editionOrigin}, Now: time.Now,
		})
		login := loginReq(t, h, email, password, "")
		if login.Code != http.StatusOK {
			t.Fatalf("login = %d %s", login.Code, login.Body.String())
		}
		return editionClient{t: t, h: h, cookie: login.Result().Cookies()[0]}
	}

	proFeatures := []string{"kiosk_multi", "app_catalog", "web_filter", "shift_mode", "oem_config", "location", "file_push", "export", "windows_agent"}
	noDevice := "00000000-0000-0000-0000-0000000000ff"

	for _, edition := range []string{"essential", "professional", "enterprise", ""} {
		name := edition
		if name == "" {
			name = "unlicensed"
		}
		t.Run(name, func(t *testing.T) {
			c := as(edition)
			c.t = t
			locked := edition == "essential"
			or := func(code int) int {
				if locked {
					return http.StatusForbidden
				}
				return code
			}

			var lic struct {
				Locked []string `json:"locked_features"`
			}
			_ = json.Unmarshal(c.want(200, "GET", "/v1/license", ""), &lic)
			for _, f := range append(slices.Clone(proFeatures), "remote_view", "geofence") {
				want := locked || (edition == "professional" && (f == "remote_view" || f == "geofence"))
				if got := slices.Contains(lic.Locked, f); got != want {
					t.Errorf("locked_features %s = %v, want %v (%v)", f, got, want, lic.Locked)
				}
			}

			_, policy := c.group(siteID, fmt.Sprintf("g-%s-%d", name, suffix), "dedicated")
			c.draft(200, policy, `{`+ruleCamera+`}`)
			c.draft(200, policy, `{"kiosk":{"allowlist":["com.example.a"],"layout":{"mode":"single"}}}`)
			for _, rule := range []string{ruleMulti, ruleWeb, ruleGPS, ruleOEM} {
				c.draft(or(200), policy, `{`+rule+`}`)
			}

			c.want(or(201), "POST", "/v1/groups", fmt.Sprintf(`{"site_id":%q,"name":"shared-%s-%d","device_mode":"shared_login"}`, siteID, name, suffix))
			c.want(or(200), "GET", "/v1/custody/sessions", "")
			c.want(or(200), "GET", "/v1/reports/usage?from=2026-01-01&to=2026-01-02", "")
			locations := c.do("GET", "/v1/devices/"+noDevice+"/locations", "")
			if (locations.Code == http.StatusForbidden) != locked {
				t.Errorf("locations = %d %s", locations.Code, locations.Body.String())
			}
			// The script platform is the PC that runs ADB for Android phones, not a Windows agent.
			if script := c.do("POST", "/v1/enrollment-scripts", `{"group_id":"`+noDevice+`","platform":"windows"}`); script.Code == http.StatusForbidden {
				t.Errorf("adb script = %d %s", script.Code, script.Body.String())
			}
		})
	}

	// A Professional customer moves down to Essential: what is in place keeps working and
	// can be switched off, nothing Professional can be added.
	t.Run("downgrade", func(t *testing.T) {
		pro, ess := as("professional"), as("essential")
		pro.t, ess.t = t, t
		group, policy := pro.group(siteID, fmt.Sprintf("down-%d", suffix), "dedicated")
		pro.draft(200, policy, `{`+ruleMulti+`,`+ruleWeb+`}`)
		pro.publish(200, policy)

		ess.draft(200, policy, `{`+ruleMulti+`,`+ruleWeb+`,`+ruleCamera+`}`)
		ess.publish(200, policy)
		ess.draft(403, policy, `{`+ruleMulti+`,`+ruleWeb+`,`+ruleGPS+`}`)
		ess.draft(403, policy, `{"kiosk":{"allowlist":["id.cendoryx.agent","com.example.a","com.example.c"],"layout":{"mode":"multi","columns":3}},`+ruleWeb+`}`)
		ess.draft(200, policy, `{"kiosk":{"allowlist":["id.cendoryx.agent","com.example.a"],"layout":{"mode":"multi","columns":3}},`+ruleWeb+`}`)
		ess.draft(200, policy, `{`+ruleCamera+`}`)
		ess.publish(200, policy)
		ess.draft(403, policy, `{`+ruleWeb+`}`)

		// A Professional draft that was never published cannot go out after the downgrade.
		pro.draft(200, policy, `{`+ruleGPS+`}`)
		ess.publish(403, policy)

		shared, _ := pro.group(siteID, fmt.Sprintf("down-shared-%d", suffix), "shared_login")
		ess.want(200, "PATCH", "/v1/groups/"+shared, `{"name":"renamed-`+fmt.Sprint(suffix)+`"}`)
		ess.want(200, "PATCH", "/v1/groups/"+shared, `{"device_mode":"shared_login"}`)
		ess.want(403, "PATCH", "/v1/groups/"+shared, `{"device_mode":"shared_anonymous"}`)
		ess.want(403, "PATCH", "/v1/groups/"+group, `{"device_mode":"shared_login"}`)
		ess.want(200, "PATCH", "/v1/groups/"+shared, `{"device_mode":"dedicated"}`)

		var op struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(pro.want(201, "POST", "/v1/operators", fmt.Sprintf(`{"site_id":%q,"employee_id":"E%d","name":"Operator"}`, siteID, suffix%1000000000)), &op)
		ess.want(403, "PATCH", "/v1/operators/"+op.ID, `{"name":"Other"}`)
		ess.want(200, "PATCH", "/v1/operators/"+op.ID, `{"active":false}`)
		ess.want(403, "PATCH", "/v1/operators/"+op.ID, `{"active":true}`)
		ess.want(204, "DELETE", "/v1/operators/"+op.ID, "")

		// Location keeps arriving only where the published policy already had it on.
		var token struct {
			Token string `json:"token"`
		}
		_ = json.Unmarshal(ess.want(201, "POST", "/v1/enrollment-tokens", `{"group_id":"`+group+`"}`), &token)
		agent := func(path, bearer, body string) []byte {
			t.Helper()
			req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+bearer)
			rr := httptest.NewRecorder()
			ess.h.ServeHTTP(rr, req)
			if rr.Code != 200 && rr.Code != 201 {
				t.Fatalf("POST %s = %d %s", path, rr.Code, rr.Body.String())
			}
			return rr.Body.Bytes()
		}
		var dev enrollResponse
		_ = json.Unmarshal(agent("/v1/agent/enroll", token.Token, fmt.Sprintf(`{"device_key":"ed-%d","platform":"android","serial_number":"ED-%d"}`, suffix, suffix)), &dev)
		sequence := 0
		upload := func() eventResult {
			t.Helper()
			sequence++
			var out eventsResponse
			_ = json.Unmarshal(agent("/v1/agent/events", dev.Credential, fmt.Sprintf(`{"events":[{"client_event_id":"11111111-2222-4333-8444-%012d","kind":"location","sequence":%d,"payload":{"lat":1,"lng":2}}]}`, (suffix+int64(sequence))%1000000000000, sequence)), &out)
			if len(out.Results) != 1 {
				t.Fatalf("results = %+v", out.Results)
			}
			return out.Results[0]
		}
		if got := upload(); got.Disposition != store.EventRejected || got.Reason != "edition" {
			t.Errorf("location without a location policy = %+v", got)
		}
		pro.draft(200, policy, `{`+ruleGPS+`}`)
		pro.publish(200, policy)
		if got := upload(); got.Disposition != store.EventAccepted {
			t.Errorf("location under the grandfathered policy = %+v", got)
		}
	})
}
