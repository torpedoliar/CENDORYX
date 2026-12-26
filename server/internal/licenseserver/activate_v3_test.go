package licenseserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

// Activation codes only issue v2 files, which a v3 MDM refuses to honour: activating one there
// must change nothing and must not spend the one-time code.
func TestActivationCodeCannotReplaceAnInstalledV3License(t *testing.T) {
	e := newDREnv(t, NewMemStore())
	srv := httptest.NewServer(e.h.handler)
	defer srv.Close()
	var ac struct {
		Code string `json:"code"`
	}
	rec := e.h.do(http.MethodPost, "/v1/activation-codes", map[string]any{
		"customer_id": e.cust, "edition": "professional", "term": "annual", "seats": 10, "duration_months": 12, "valid_hours": 24,
	}, e.op)
	_ = json.Unmarshal(rec.Body.Bytes(), &ac)
	if ac.Code == "" {
		t.Fatalf("activation code = %d %s", rec.Code, rec.Body.String())
	}

	e.install(e.signedSet(7))
	ctx := context.Background()
	before, _ := e.db.GetInstalledLicenseSet(ctx)
	beforeFile := append([]byte(nil), e.db.vals[signedFileKey]...)

	err := e.mdm.Apply(ctx, "activate", srv.URL, ac.Code, nil, store.SettingsAudit{}, e.h.now)
	if !errors.Is(err, license.ErrDowngradeV2) {
		t.Fatalf("activate on a v3 MDM = %v, want downgrade refused", err)
	}
	after, _ := e.db.GetInstalledLicenseSet(ctx)
	if after.FormatVersion != 3 || after.Sequence != 7 || !bytes.Equal(after.SignedFile, before.SignedFile) || !bytes.Equal(e.db.vals[signedFileKey], beforeFile) {
		t.Fatalf("installed license changed: format %d sequence %d", after.FormatVersion, after.Sequence)
	}

	holder := new(identity.Holder)
	holder.Set(newDRIdentity(t))
	fresh := &Lifecycle{DB: newMemLifecycleSetDB(), Identity: holder, Ring: e.h.authority.KeyRing(), Version: "0.3.0", noAutoCheckIn: true}
	if err := fresh.Apply(ctx, "activate", srv.URL, ac.Code, nil, store.SettingsAudit{}, e.h.now); err != nil {
		t.Fatalf("the refused attempt spent the code: %v", err)
	}
	// The activation was an authenticated answer from the License Server: the card must not
	// say "never connected" until the next background check-in.
	if st, err := fresh.Status(ctx); err != nil || st.LastCheckIn == nil || st.LastAttemptAt == nil || st.LastResult != ResultOK {
		t.Fatalf("status after activation = %+v (%v), want a recorded check-in", st, err)
	}
}
