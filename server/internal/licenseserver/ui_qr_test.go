package licenseserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestUIQRMarkupAndAssets pins the offline 2FA QR structure without a browser: the vendored
// generator is embedded and loaded before app.js, every 2FA secret block has a QR container,
// app.js renders a QR wherever it shows an otpauth URI, CSP stays self-only, and no CDN or
// external URL sneaks into the offline dashboard.
func TestUIQRMarkupAndAssets(t *testing.T) {
	html := readEmbeddedFile(t, "ui/index.html")

	if _, err := uiFiles.ReadFile("ui/vendor/qrcode.js"); err != nil {
		t.Fatalf("vendored QR generator missing from embed: %v", err)
	}
	if _, err := uiFiles.ReadFile("ui/vendor/qrcode-LICENSE.txt"); err != nil {
		t.Fatalf("vendored QR generator license missing: %v", err)
	}

	qrTag := strings.Index(html, `<script src="/assets/vendor/qrcode.js"></script>`)
	appTag := strings.Index(html, `<script src="/assets/app.js"></script>`)
	if qrTag < 0 || appTag < 0 || qrTag > appTag {
		t.Fatalf("index.html must load /assets/vendor/qrcode.js before app.js (qr=%d app=%d)", qrTag, appTag)
	}

	for _, id := range []string{"wiz-totp-qr", "self-enroll-qr", "settings-2fa-qr", "op-2fa-qr", "new-operator-totp-qr"} {
		if !strings.Contains(html, `id="`+id+`"`) {
			t.Fatalf("index.html missing QR container #%s", id)
		}
	}

	// Offline guarantee: the UI must never reference an external origin.
	lowerHTML := strings.ToLower(html)
	for _, bad := range []string{"https://cdn", "http://cdn", "unpkg.com", "jsdelivr", "cdnjs", "googleapis.com"} {
		if strings.Contains(lowerHTML, bad) {
			t.Fatalf("index.html references external asset %q", bad)
		}
	}

	appJS := readEmbeddedFile(t, "ui/app.js")
	if !strings.Contains(appJS, "function renderQr(") {
		t.Fatal("app.js missing renderQr helper")
	}
	// Every place that displays an otpauth URI must render it as a QR right after.
	for _, needle := range []string{
		"$('op-2fa-secret').textContent = res.data.totp_secret + ' (' + res.data.otpauth_uri + ')';\n            renderQr($('op-2fa-qr'), res.data.otpauth_uri);",
		"$('self-enroll-secret').textContent = res.data.totp_secret + ' (' + res.data.otpauth_uri + ')';\n        renderQr($('self-enroll-qr'), res.data.otpauth_uri);",
		"$('settings-2fa-secret').textContent = res.data.totp_secret + ' (' + res.data.otpauth_uri + ')';\n      renderQr($('settings-2fa-qr'), res.data.otpauth_uri);",
		"$('wiz-totp-secret').textContent = totpRes.data.totp_secret + ' (' + totpRes.data.otpauth_uri + ')';\n      renderQr($('wiz-totp-qr'), totpRes.data.otpauth_uri);",
		"$('new-operator-totp').textContent = res.data.totp_secret + ' (' + res.data.otpauth_uri + ')';\n        renderQr($('new-operator-totp-qr'), res.data.otpauth_uri);",
	} {
		if !strings.Contains(appJS, needle) {
			t.Fatalf("app.js does not render a QR next to an otpauth display:\n%s", needle)
		}
	}
	// The secret must never be logged.
	for _, bad := range []string{"console.log(totp", "console.log(secret", "console.log(res.data.totp_secret"} {
		if strings.Contains(appJS, bad) {
			t.Fatalf("app.js logs a 2FA secret: %q", bad)
		}
	}

	// CSP still forbids everything but this origin (no CDN, no inline script).
	h := newTestHarness(t)
	rec := h.do(http.MethodGet, "/", nil, nil)
	csp := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", "script-src 'self'", "connect-src 'self'", "img-src 'self' data:"} {
		if !strings.Contains(csp, want) {
			t.Fatalf("CSP %q missing %q", csp, want)
		}
	}

	// The vendored asset is served from the embed with a JS content type.
	req := httptest.NewRequest(http.MethodGet, "/assets/vendor/qrcode.js", nil)
	recJS := httptest.NewRecorder()
	h.handler.ServeHTTP(recJS, req)
	if recJS.Code != http.StatusOK || !strings.Contains(recJS.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("GET /assets/vendor/qrcode.js = %d ct=%q", recJS.Code, recJS.Header().Get("Content-Type"))
	}
	if !strings.Contains(recJS.Body.String(), "QR Code Generator") {
		t.Fatal("served qrcode.js is not the vendored generator")
	}
}
