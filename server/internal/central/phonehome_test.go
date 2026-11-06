package central

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestReportPostsFactsAndKey(t *testing.T) {
	var gotAuth, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		buf := make([]byte, 4096)
		n, _ := r.Body.Read(buf)
		gotBody = string(buf[:n])
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	c := &Client{URL: srv.URL, Key: "reg-key", HTTP: srv.Client()}
	if err := c.Report(context.Background(), Facts{SeatsUsed: 12, DeviceCount: 12, LicenseState: "licensed"}); err != nil {
		t.Fatalf("report: %v", err)
	}
	if gotAuth != "bearer reg-key" {
		t.Fatalf("auth = %q", gotAuth)
	}
	if gotBody == "" || gotBody[0] != '{' {
		t.Fatalf("body = %q", gotBody)
	}
}

func TestUnregisteredClientIsANoOp(t *testing.T) {
	var c *Client
	if err := c.Report(context.Background(), Facts{}); err != nil {
		t.Fatalf("nil client reported: %v", err)
	}
	if err := (&Client{}).Report(context.Background(), Facts{}); err != nil {
		t.Fatalf("empty client reported: %v", err)
	}
}
