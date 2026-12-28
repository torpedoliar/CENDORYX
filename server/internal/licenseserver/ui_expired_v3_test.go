package licenseserver

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
)

// The home page lists a v3 server whose seat packages ran out. Its aggregate has no
// expires_at, so it needs the lapse date the server computes.
func TestUIHomeListsExpiredV3Server(t *testing.T) {
	now := time.Now().UTC()
	ended := now.Add(-48 * time.Hour)
	set := license.Set{FormatVersion: license.SetFormatVersion, Packages: []license.Package{{
		PackageID: "p", Kind: license.PackageKindBase, Seats: 5, Edition: "essential", Term: "annual", ExpiresAt: &ended,
	}}}
	raw, err := json.Marshal(license.SetFile{Set: set})
	if err != nil {
		t.Fatal(err)
	}
	agg, err := json.Marshal(ComputeInstallationAggregate(Installation{}, &LicenseSetRecord{FormatVersion: 3, SignedFile: raw}, now))
	if err != nil {
		t.Fatal(err)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found in PATH")
	}
	appJS := readEmbeddedFile(t, "ui/app.js")
	start := strings.Index(appJS, "function instExpired(")
	if start < 0 {
		t.Fatal("instExpired missing")
	}
	script := appJS[start:start+strings.Index(appJS[start:], "\n  }")+4] + `
const cancelled = { state: 'expired' };
console.log([instExpired({ latest_set_format: 3, aggregate: ` + string(agg) + ` }), instExpired({ latest_set_format: 3, aggregate: cancelled })].join());`
	out, err := exec.Command(node, "-e", script).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	if strings.TrimSpace(string(out)) != "true,false" {
		t.Fatalf("expired, cancelled = %s (aggregate %s)", out, agg)
	}
}
