package licenseserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// TestInstallationCustomerDrilldown pins the Task 7 read contract: the customer-scoped listing
// only returns that customer's installations, the activity endpoint binds installation to the
// customer in SQL (not just in the URL), and a foreign installation id answers 404 without
// leaking rows.
func TestInstallationCustomerDrilldown(t *testing.T) {
	h := newTestHarness(t)
	st := h.store
	op := h.signIn(h.opEmail, h.opPass, h.opTOTP)

	recA := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Drill A"}, op)
	var custA Customer
	_ = json.Unmarshal(recA.Body.Bytes(), &custA)
	recB := h.do(http.MethodPost, "/v1/customers", map[string]string{"name": "Drill B"}, op)
	var custB Customer
	_ = json.Unmarshal(recB.Body.Bytes(), &custB)

	pub, _, fp := newInstKeys(t)
	instA := newUUIDString()
	instB := newUUIDString()
	ctx := h.now
	for _, spec := range []struct{ cust, inst string }{{custA.ID, instA}, {custB.ID, instB}} {
		rc, err := st.CreateRegistrationCode(context.Background(), RegistrationCodeCreate{
			CustomerID: spec.cust, CodeHash: sha256HexString("CDX-REG-" + spec.inst[:5] + "-" + spec.inst[5:10]),
			ExpiresAt: ctx.Add(time.Hour),
		}, ctx)
		if err != nil {
			t.Fatalf("CreateRegistrationCode: %v", err)
		}
		if _, err := st.RedeemRegistrationCode(context.Background(), rc.CodeHash, RegistrationPayload{
			InstanceID: spec.inst, PublicKey: base64.StdEncoding.EncodeToString(pub), KeyFingerprint: fp, Name: "Server " + spec.inst[:4],
		}, "10.0.0.1", ctx); err != nil {
			t.Fatalf("RedeemRegistrationCode: %v", err)
		}
	}

	// 1. Customer-scoped listing only returns that customer's rows.
	recListA := h.do(http.MethodGet, "/v1/customers/"+custA.ID+"/installations", nil, op)
	if recListA.Code != http.StatusOK {
		t.Fatalf("GET /v1/customers/{id}/installations = %d %s", recListA.Code, recListA.Body.String())
	}
	var listOut struct {
		Installations []Installation `json:"installations"`
		Customer      Customer       `json:"customer"`
	}
	if err := json.Unmarshal(recListA.Body.Bytes(), &listOut); err != nil {
		t.Fatal(err)
	}
	if len(listOut.Installations) != 1 || listOut.Installations[0].ID != instA {
		t.Fatalf("customer A listing = %+v, want only %s", listOut.Installations, instA)
	}
	if listOut.Installations[0].CustomerID != custA.ID || listOut.Customer.ID != custA.ID {
		t.Fatalf("customer scoping broken: %+v", listOut)
	}

	// 2. Activity for an installation the caller asks to belong to another customer is 404.
	recCross := h.do(http.MethodGet, "/v1/installations/"+instA+"/activity?customer_id="+custB.ID, nil, op)
	if recCross.Code != http.StatusNotFound {
		t.Fatalf("cross-customer activity = %d %s, want 404", recCross.Code, recCross.Body.String())
	}

	// 3. Matching customer returns rows for this installation only.
	recAct := h.do(http.MethodGet, "/v1/installations/"+instA+"/activity?customer_id="+custA.ID, nil, op)
	if recAct.Code != http.StatusOK {
		t.Fatalf("activity = %d %s", recAct.Code, recAct.Body.String())
	}
	var actOut struct {
		Activity []InstallationActivity `json:"activity"`
	}
	if err := json.Unmarshal(recAct.Body.Bytes(), &actOut); err != nil {
		t.Fatal(err)
	}
	if len(actOut.Activity) != 0 {
		t.Fatalf("fresh installation should have no activity yet: %+v", actOut.Activity)
	}

	// 4. Viewer may read (official read role), anonymous may not.
	viewer := h.signIn(h.viewerEmail, h.viewerPass, h.viewerTOTP)
	if rec := h.do(http.MethodGet, "/v1/customers/"+custA.ID+"/installations", nil, viewer); rec.Code != http.StatusOK {
		t.Fatalf("viewer listing = %d %s", rec.Code, rec.Body.String())
	}
	if rec := h.do(http.MethodGet, "/v1/customers/"+custA.ID+"/installations", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous listing = %d %s, want 401", rec.Code, rec.Body.String())
	}

	// 5. Unknown customer is a clean 404, not an empty list that looks like real data.
	if rec := h.do(http.MethodGet, "/v1/customers/"+newUUIDString()+"/installations", nil, op); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown customer = %d %s, want 404", rec.Code, rec.Body.String())
	}
}
