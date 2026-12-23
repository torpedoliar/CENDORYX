package licenseserver

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The console builds a Kode Koneksi from public_url, so every role that may list registration
// codes receives it, and nothing else from the Owner-only settings.
func TestRegistrationCodeListExposesOnlyPublicURL(t *testing.T) {
	h := newTestHarness(t)
	roles := []struct{ name, email, pass, totp string }{
		{"owner", h.ownerEmail, h.ownerPass, h.ownerTOTP},
		{"operator", h.opEmail, h.opPass, h.opTOTP},
		{"viewer", h.viewerEmail, h.viewerPass, h.viewerTOTP},
	}
	cookies := map[string]*http.Cookie{}
	for _, r := range roles {
		cookies[r.name] = h.signIn(r.email, r.pass, r.totp)
	}
	check := func(want string) {
		t.Helper()
		for _, r := range roles {
			rec := h.do(http.MethodGet, "/v1/registration-codes", nil, cookies[r.name])
			if rec.Code != http.StatusOK {
				t.Fatalf("%s list = %d %s", r.name, rec.Code, rec.Body.String())
			}
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			keys := make([]string, 0, len(body))
			for k := range body {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			if got := strings.Join(keys, ","); got != "public_url,registration_codes" {
				t.Fatalf("%s response keys = %s", r.name, got)
			}
			if body["public_url"] != want {
				t.Fatalf("%s public_url = %v, want %q", r.name, body["public_url"], want)
			}
		}
	}

	check("")
	if rec := h.do(http.MethodPut, "/v1/settings", map[string]any{"public_url": "https://lisensi.vendor.example", "smtp_addr": "smtp.vendor.example:587"}, cookies["owner"]); rec.Code != http.StatusOK {
		t.Fatalf("put settings = %d %s", rec.Code, rec.Body.String())
	}
	check("https://lisensi.vendor.example")

	for _, role := range []string{"operator", "viewer"} {
		if rec := h.do(http.MethodGet, "/v1/settings", nil, cookies[role]); rec.Code != http.StatusForbidden {
			t.Fatalf("%s GET /v1/settings = %d, want 403", role, rec.Code)
		}
	}
	if rec := h.do(http.MethodGet, "/v1/registration-codes", nil, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous list = %d, want 401", rec.Code)
	}
}

// testdata/kode-koneksi-contoh.json is the fake sample MDM Web reads; it must stay valid per contract.
func TestKodeKoneksiFixtureMatchesContract(t *testing.T) {
	raw, err := os.ReadFile("testdata/kode-koneksi-contoh.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Code string            `json:"kode_koneksi"`
		Isi  map[string]string `json:"isi"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	body, ok := strings.CutPrefix(doc.Code, "CDX1.")
	if !ok {
		t.Fatalf("missing CDX1. prefix: %q", doc.Code)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(decoded, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got["u"] != doc.Isi["u"] || got["k"] != doc.Isi["k"] || got["f"] != doc.Isi["f"] {
		t.Fatalf("decoded %v does not match isi %v", got, doc.Isi)
	}
	if !strings.HasPrefix(got["u"], "https://") || !strings.HasPrefix(got["k"], "CDX-REG-") ||
		!regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(got["f"]) {
		t.Fatalf("invalid fields: %v", got)
	}
}
