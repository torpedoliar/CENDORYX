package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/store"
)

type fakeOperatorStore struct {
	fakeReader
	created    store.Operator
	createErr  error
	updated    store.Operator
	updateErr  error
	deletedID  string
	deleteErr  error
	ops        []store.Operator
	listCalled int
}

func (f *fakeOperatorStore) ListOperators(_ context.Context, tenantID, siteID string, pageSize int, token string) (store.OperatorPage, error) {
	f.listCalled++
	f.gotTenant, f.gotFilter = tenantID, store.Filter{SiteID: siteID}
	return store.OperatorPage{Operators: f.ops, NextToken: ""}, nil
}

func (f *fakeOperatorStore) CreateOperator(_ context.Context, tenantID string, op store.Operator, _ store.AuditActor, _ time.Time) (store.Operator, error) {
	f.gotTenant = tenantID
	if f.createErr != nil {
		return store.Operator{}, f.createErr
	}
	op.TenantID = tenantID
	op.ID = "00000000-0000-0000-0000-0000000000e1"
	f.created = op
	return op, nil
}

func (f *fakeOperatorStore) UpdateOperator(_ context.Context, tenantID, operatorID string, patch store.OperatorPatch, _ store.AuditActor, _ time.Time) (store.Operator, error) {
	if f.updateErr != nil {
		return store.Operator{}, f.updateErr
	}
	out := store.Operator{ID: operatorID, TenantID: tenantID, SiteID: "00000000-0000-0000-0000-000000000021",
		EmployeeID: "EMP-1", Name: "Renamed", Active: true, CreatedAt: time.Now()}
	if patch.Active != nil {
		out.Active = *patch.Active
	}
	f.updated = out
	return out, nil
}

func (f *fakeOperatorStore) DeleteOperator(_ context.Context, tenantID, operatorID string, _ store.AuditActor, _ time.Time) error {
	if f.deleteErr != nil {
		return f.deleteErr
	}
	f.deletedID = operatorID
	return nil
}

func operatorServer(t *testing.T, role string, store_ *fakeOperatorStore) (http.Handler, string) {
	t.Helper()
	secret, err := auth.NewTOTPSecret()
	if err != nil {
		t.Fatalf("totp secret: %v", err)
	}
	fa := newFakeAuth(t, testPassword, secret, "owner")
	fa.admin.Role = role
	fa.session = store.Session{AdminID: "admin-1", TenantID: "00000000-0000-0000-0000-000000000011",
		Email: "owner@example.com", DisplayName: "Owner", Role: role, ExpiresAt: time.Now().Add(time.Hour)}
	h := New(Options{Auth: fa, Devices: store_, AllowedOrigins: []string{"http://localhost:5173"}, Now: time.Now})
	code, _ := auth.TOTPCode(secret, uint64(time.Now().Unix()/30))
	login := loginReq(t, h, "owner@example.com", testPassword, code)
	if login.Code != http.StatusOK {
		t.Fatalf("login=%d", login.Code)
	}
	return h, login.Result().Cookies()[0].Value
}

func operatorDo(h http.Handler, method, path, body, cookie string) *httptest.ResponseRecorder {
	var payload io.Reader
	if body != "" {
		payload = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, payload)
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: cookie})
	req.Header.Set("Origin", "http://localhost:5173")
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr
}

// The operator CRUD follows people.manage (owner/admin/operator-manager); helpdesk and
// viewer are refused before any store call. Origin guard applies to the writes.
func TestOperatorRoutesRoleMatrix(t *testing.T) {
	st := &fakeOperatorStore{ops: []store.Operator{{ID: "00000000-0000-0000-0000-0000000000e1", EmployeeID: "EMP-1", Name: "One", Active: true}}}
	for _, tc := range []struct {
		role  string
		want  int
		want2 int
	}{{"owner", http.StatusOK, http.StatusCreated}, {"admin", http.StatusOK, http.StatusCreated},
		{"operator_manager", http.StatusOK, http.StatusCreated}, {"helpdesk", http.StatusForbidden, http.StatusForbidden},
		{"viewer", http.StatusForbidden, http.StatusForbidden}} {
		t.Run(tc.role, func(t *testing.T) {
			h, cookie := operatorServer(t, tc.role, st)
			rr := operatorDo(h, http.MethodGet, "/v1/operators", "", cookie)
			if rr.Code != tc.want {
				t.Fatalf("GET %s status=%d want=%d body=%s", tc.role, rr.Code, tc.want, rr.Body.String())
			}
			rr = operatorDo(h, http.MethodPost, "/v1/operators", `{"site_id":"00000000-0000-0000-0000-000000000021","employee_id":"EMP-9","name":"Nine"}`, cookie)
			if rr.Code != tc.want2 {
				t.Fatalf("POST %s status=%d want=%d body=%s", tc.role, rr.Code, tc.want2, rr.Body.String())
			}
		})
	}
}

func TestCreateOperatorValidatesAndPassesTenant(t *testing.T) {
	st := &fakeOperatorStore{}
	h, cookie := operatorServer(t, "operator_manager", st)
	rr := operatorDo(h, http.MethodPost, "/v1/operators",
		`{"site_id":"00000000-0000-0000-0000-000000000021","employee_id":"  EMP-2  ","name":"Two","department":"Packaging","preferred_language":"id"}`, cookie)
	if rr.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if st.created.EmployeeID != "EMP-2" || st.created.Name != "Two" || st.created.Department == nil || *st.created.Department != "Packaging" || !st.created.Active {
		t.Fatalf("created = %+v (inputs must be trimmed, active defaults true)", st.created)
	}
	if st.gotTenant != "00000000-0000-0000-0000-000000000011" {
		t.Fatalf("tenant = %q, want the session tenant", st.gotTenant)
	}
	var out operatorDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.EmployeeID != "EMP-2" || out.Active != true {
		t.Fatalf("dto = %+v", out)
	}
	if out.CreatedAt == "" {
		t.Fatal("created_at missing")
	}
	// Unknown fields are refused, never silently ignored (a typo must not create an
	// operator missing its data).
	rr = operatorDo(h, http.MethodPost, "/v1/operators",
		`{"site_id":"00000000-0000-0000-0000-000000000021","employee_id":"EMP-3","name":"Three","pin_verifier":"x"}`, cookie)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status=%d, want 400", rr.Code)
	}
	// Validation failures.
	for _, body := range []string{
		`{"site_id":"not-a-uuid","employee_id":"EMP-4","name":"Four"}`,
		`{"site_id":"00000000-0000-0000-0000-000000000021","employee_id":"   ","name":"Four"}`,
		`{"site_id":"00000000-0000-0000-0000-000000000021","employee_id":"EMP-4","name":"  "}`,
	} {
		rr = operatorDo(h, http.MethodPost, "/v1/operators", body, cookie)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("%s status=%d, want 400", body, rr.Code)
		}
	}
}

func TestOperatorWriteErrorsMapToStatuses(t *testing.T) {
	st := &fakeOperatorStore{}
	h, cookie := operatorServer(t, "owner", st)
	rr := operatorDo(h, http.MethodPost, "/v1/operators",
		`{"site_id":"00000000-0000-0000-0000-000000000021","employee_id":"EMP-1","name":"Dup"}`, cookie)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", rr.Code, rr.Body.String())
	}
	st.createErr = store.ErrOperatorExists
	rr = operatorDo(h, http.MethodPost, "/v1/operators",
		`{"site_id":"00000000-0000-0000-0000-000000000021","employee_id":"EMP-1","name":"Dup"}`, cookie)
	if rr.Code != http.StatusConflict {
		t.Fatalf("duplicate status=%d, want 409", rr.Code)
	}
	st.updateErr = store.ErrOperatorNotFound
	rr = operatorDo(h, http.MethodPatch, "/v1/operators/00000000-0000-0000-0000-0000000000e2",
		`{"active":false}`, cookie)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("update missing status=%d, want 404", rr.Code)
	}
	st.deleteErr = store.ErrOperatorInUse
	rr = operatorDo(h, http.MethodDelete, "/v1/operators/00000000-0000-0000-0000-0000000000e2", "", cookie)
	if rr.Code != http.StatusConflict {
		t.Fatalf("delete in-use status=%d, want 409", rr.Code)
	}
	st.deleteErr = nil
	rr = operatorDo(h, http.MethodDelete, "/v1/operators/00000000-0000-0000-0000-0000000000e2", "", cookie)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("delete status=%d, want 204", rr.Code)
	}
	if st.deletedID != "00000000-0000-0000-0000-0000000000e2" {
		t.Fatalf("delete id = %q", st.deletedID)
	}
}

// Deactivating (not deleting) is the custody-friendly edit: history keeps its FK target.
func TestUpdateOperatorDeactivates(t *testing.T) {
	st := &fakeOperatorStore{}
	h, cookie := operatorServer(t, "admin", st)
	rr := operatorDo(h, http.MethodPatch, "/v1/operators/00000000-0000-0000-0000-0000000000e1",
		`{"active":false}`, cookie)
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var out operatorDTO
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Active {
		t.Fatalf("deactivation ignored: %+v", out)
	}
}
