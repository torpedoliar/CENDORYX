package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cendoryx/cendoryx/server/internal/license"
)

func TestWriteApplyLicenseErrorSwitchUnknownKeyVsImport(t *testing.T) {
	err := fmt.Errorf("verify server proof: %w", license.ErrUnknownKeyID)

	recSwitch := httptest.NewRecorder()
	writeApplyLicenseError(recSwitch, "switch", err)
	if recSwitch.Code != http.StatusUnprocessableEntity {
		t.Fatalf("switch status code = %d, want 422", recSwitch.Code)
	}
	var switchBody statusResponse
	if err := json.Unmarshal(recSwitch.Body.Bytes(), &switchBody); err != nil {
		t.Fatal(err)
	}
	if switchBody.Status != "untrusted_authority" {
		t.Fatalf("switch unknown key status = %q, want %q", switchBody.Status, "untrusted_authority")
	}

	recImport := httptest.NewRecorder()
	writeApplyLicenseError(recImport, "import", err)
	if recImport.Code != http.StatusUnprocessableEntity {
		t.Fatalf("import status code = %d, want 422", recImport.Code)
	}
	var importBody statusResponse
	if err := json.Unmarshal(recImport.Body.Bytes(), &importBody); err != nil {
		t.Fatal(err)
	}
	if importBody.Status != "license_error" {
		t.Fatalf("import unknown key status = %q, want %q", importBody.Status, "license_error")
	}
}
