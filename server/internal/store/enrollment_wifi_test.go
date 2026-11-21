package store

import (
	"context"
	"testing"
	"time"
)

// Task 4: a token stores its Wi-Fi network (sealed password as given, security, hidden)
// and the list shows the SSID but never the password.
func TestEnrollmentTokenStoresWifi(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	f := openPolicyFixture(t, ctx)
	now := time.Now().UTC().Truncate(time.Microsecond)
	tok, err := f.app.IssueEnrollmentToken(ctx, probeTenantA, IssueEnrollment{GroupID: f.groupA, ServerAddress: "https://mdm.example",
		TokenHash: HashEnrollmentToken(f.tag + "-wifi"), ExpiresAt: now.Add(time.Hour), MaxUses: 1,
		WifiSSID: "Gudang 2", WifiPasswordSealed: []byte("sealed-bytes"), WifiSecurity: "WPA", WifiHidden: true}, now, f.actor)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if tok.WifiSSID != "Gudang 2" || tok.WifiSecurity != "WPA" || !tok.WifiHidden {
		t.Fatalf("issued = %+v", tok)
	}
	var sealed []byte
	if err := f.mig.pool.QueryRow(ctx, "SELECT wifi_password_ciphertext FROM enrollment_token WHERE id = $1", tok.ID).Scan(&sealed); err != nil || string(sealed) != "sealed-bytes" {
		t.Fatalf("stored ciphertext = %q, %v", sealed, err)
	}
	// Without Wi-Fi the columns stay empty and the list reads them as such.
	plain, err := f.app.IssueEnrollmentToken(ctx, probeTenantA, IssueEnrollment{GroupID: f.groupA, ServerAddress: "https://mdm.example",
		TokenHash: HashEnrollmentToken(f.tag + "-nowifi"), ExpiresAt: now.Add(time.Hour), MaxUses: 1, WifiHidden: true}, now, f.actor)
	if err != nil {
		t.Fatalf("issue plain: %v", err)
	}
	if plain.WifiSSID != "" || plain.WifiSecurity != "" || plain.WifiHidden {
		t.Fatalf("plain = %+v", plain)
	}
	page, err := f.app.ListEnrollmentTokens(ctx, probeTenantA, 100, "")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, x := range page.Tokens {
		if x.ID == tok.ID {
			found = x.WifiSSID == "Gudang 2" && x.WifiSecurity == "WPA"
		}
	}
	if !found {
		t.Fatal("the list does not show the token's Wi-Fi")
	}
}
