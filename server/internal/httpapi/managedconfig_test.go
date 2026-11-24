package httpapi

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cendoryx/cendoryx/server/internal/managedconfig"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type schemaPolicyFixture struct {
	fakePolicies
	device string
	tenant string
}

func (f *schemaPolicyFixture) ReplaceManagedConfigSchemas(_ context.Context, tenant, device string, _ []managedconfig.Schema) error {
	f.tenant, f.device = tenant, device
	return nil
}

func (*schemaPolicyFixture) ListManagedConfigSchemas(context.Context, string, string, string, string) ([]store.ManagedConfigSchema, string, error) {
	return nil, "", store.ErrPolicyNotFound
}

func TestSchemaSnapshotUsesCertificateIdentity(t *testing.T) {
	f := &schemaPolicyFixture{}
	h := New(Options{Policies: f, Enrollment: &fakeDevice{}})
	for _, tc := range []struct {
		body string
		cert bool
		want int
	}{
		{`{"schemas":[]}`, false, 401},
		{`{"schemas":[],"tenant_id":"other"}`, true, 400},
		{`{"schemas":[{"package":"com.example.app","fields":[{"key":"x","type":"string","default":"secret"}]}]}`, true, 400},
		{`{"schemas":null}`, true, 400},
		{`{"schemas":[]}`, true, 204},
	} {
		r := httptest.NewRequest("POST", "/v1/agent/managed-config/schemas", strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer test")
		if tc.cert {
			r.TLS = &tls.ConnectionState{PeerCertificates: []*x509.Certificate{{Raw: []byte{1}}}}
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("status=%d want=%d body=%s", w.Code, tc.want, w.Body.String())
		}
		if tc.want != 204 && f.device != "" {
			t.Fatal("rejected request reached store")
		}
	}
	if f.device != "dev-1" || f.tenant != probeManagedTenant {
		t.Fatalf("identity=%s/%s", f.tenant, f.device)
	}
}

const probeManagedTenant = "00000000-0000-0000-0000-000000000011"
