package licenseserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/release"
)

func TestPGStoreEndToEnd(t *testing.T) {
	url := os.Getenv("CENDORYX_CENTRAL_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("CENDORYX_CENTRAL_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer pool.Close()

	st := NewPGStore(pool)
	box := testBox(t)
	now := time.Now().UTC().Truncate(time.Second)
	suffix := time.Now().UnixNano()

	// Authority key persistence.
	authMgr, err := LoadOrInitAuthority(ctx, st, box, now)
	if err != nil {
		t.Fatalf("LoadOrInitAuthority: %v", err)
	}
	if authMgr.ActiveKeyID() == "" {
		t.Fatal("empty active key id")
	}

	// Operator create + session + login throttle.
	passHash, _ := auth.HashPassword("pg-operator-password-123")
	totpSec, _ := auth.NewTOTPSecret()
	email := fmt.Sprintf("pg-op-%d@vendor.example", suffix)
	sealedTOTP, _ := box.Seal([]byte(totpSec), "operator_totp:"+email)
	op, err := st.CreateOperator(ctx, OperatorCreate{
		Email:            email,
		DisplayName:      "PG Op",
		Role:             RoleOwner,
		PasswordHash:     passHash,
		TOTPSecretSealed: sealedTOTP,
	}, now)
	if err != nil {
		t.Fatalf("CreateOperator: %v", err)
	}
	_, tokHash, _ := auth.NewSessionToken()
	if err := st.CreateSession(ctx, op.ID, tokHash, now.Add(time.Hour), now); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if got, err := st.LookupSession(ctx, tokHash, now); err != nil || got.Operator.ID != op.ID {
		t.Fatalf("LookupSession = %+v, %v", got, err)
	}
	if err := st.RevokeSession(ctx, tokHash); err != nil {
		t.Fatalf("RevokeSession: %v", err)
	}
	if _, err := st.LookupSession(ctx, tokHash, now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LookupSession after revoke = %v, want ErrNotFound", err)
	}

	// Customer + activation code atomic one-time redemption.
	cust, err := st.CreateCustomer(ctx, CustomerInput{Name: fmt.Sprintf("PT PG %d", suffix)}, op.ID, op.Email, now)
	if err != nil {
		t.Fatalf("CreateCustomer: %v", err)
	}
	rawCode := fmt.Sprintf("CDX-%d", suffix)
	codeHash := sha256HexString(rawCode)
	_, err = st.CreateActivationCode(ctx, ActivationCodeCreate{
		CustomerID:     cust.ID,
		CodeHash:       codeHash,
		CodePrefix:     rawCode[:8],
		Label:          "PG Test",
		Seats:          75,
		Edition:        "enterprise",
		Term:           "annual",
		DurationMonths: 12,
		ExpiresAt:      now.Add(24 * time.Hour),
		CreatedBy:      op.ID,
		ActorLabel:     op.Email,
	}, now)
	if err != nil {
		t.Fatalf("CreateActivationCode: %v", err)
	}

	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	sum := sha256.Sum256(pub)
	fp := hex.EncodeToString(sum[:])
	instID := newUUIDString()

	issueFn := func(code ActivationCode) (IssuedLicense, error) {
		lf, raw, keyID, err := authMgr.SignLicenseV2(instID, fp, code.Seats, code.Edition, code.Term, code.DurationMonths, 0, now)
		if err != nil {
			return IssuedLicense{}, err
		}
		return IssuedLicense{
			InstallationID: instID,
			KeyID:          keyID,
			FormatVersion:  2,
			Seats:          lf.License.Seats,
			Edition:        lf.License.Edition,
			Term:           lf.License.Term,
			IssuedAt:       lf.License.IssuedAt,
			ExpiresAt:      lf.License.ExpiresAt,
			SignedFile:     raw,
			IssuedBy:       op.ID,
		}, nil
	}

	inst, lic, err := st.RedeemActivationCode(ctx, codeHash, ActivationPayload{
		InstanceID:     instID,
		PublicKey:      base64.StdEncoding.EncodeToString(pub),
		KeyFingerprint: fp,
		Name:           "PG Inst",
		Platform:       "linux",
		ServerVersion:  "0.2.0",
	}, "127.0.0.1", now, issueFn)
	if err != nil {
		t.Fatalf("RedeemActivationCode: %v", err)
	}
	if _, err := license.VerifyForInstallation(lic.SignedFile, authMgr.KeyRing(), inst.ID, fp); err != nil {
		t.Fatalf("VerifyForInstallation: %v", err)
	}
	if _, _, err := st.RedeemActivationCode(ctx, codeHash, ActivationPayload{
		InstanceID:     newUUIDString(),
		PublicKey:      base64.StdEncoding.EncodeToString(pub),
		KeyFingerprint: fp,
	}, "127.0.0.1", now, issueFn); !errors.Is(err, ErrCodeUsed) {
		t.Fatalf("second redeem = %v, want ErrCodeUsed", err)
	}

	// Revoke license & audit log check.
	if _, err := st.RevokeLicense(ctx, lic.ID, "pg test revoke", op.ID, op.Email, now); err != nil {
		t.Fatalf("RevokeLicense: %v", err)
	}
	audit, err := st.ListAudit(ctx, 20)
	if err != nil || len(audit) == 0 {
		t.Fatalf("ListAudit = %d, %v", len(audit), err)
	}

	// Optional 2FA operator + release tokens + release storage + monotonic versionCode in PGStore.
	no2faEmail := fmt.Sprintf("pg-no2fa-%d@vendor.example", suffix)
	opNo2FA, err := st.CreateOperator(ctx, OperatorCreate{
		Email:        no2faEmail,
		DisplayName:  "No 2FA Op",
		Role:         RoleOperator,
		PasswordHash: passHash,
	}, now)
	if err != nil || opNo2FA.TOTPEnabled {
		t.Fatalf("CreateOperator optional 2FA = %+v, err=%v", opNo2FA, err)
	}

	tokHashBytes := sha256.Sum256([]byte(fmt.Sprintf("cdxrel_pg_%d", suffix)))
	rtok, err := st.CreateReleaseToken(ctx, "pg-ci", "cdxrel_pg", tokHashBytes[:], op.ID, now)
	if err != nil {
		t.Fatalf("CreateReleaseToken: %v", err)
	}
	if gotTok, err := st.AuthenticateReleaseToken(ctx, tokHashBytes[:], now); err != nil || gotTok.ID != rtok.ID {
		t.Fatalf("AuthenticateReleaseToken: %+v, %v", gotTok, err)
	}
	if _, err := st.RevokeReleaseToken(ctx, rtok.ID, op.ID, op.Email, now); err != nil {
		t.Fatalf("RevokeReleaseToken: %v", err)
	}
	if _, err := st.AuthenticateReleaseToken(ctx, tokHashBytes[:], now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked token auth = %v, want ErrNotFound", err)
	}

	maxCode, err := st.MaxCendoryxAndroidVersionCode(ctx)
	if err != nil {
		t.Fatalf("MaxCendoryxAndroidVersionCode: %v", err)
	}
	rel1, err := st.CreateRelease(ctx, ReleaseRecord{
		Product:            release.ProductCendoryx,
		Version:            fmt.Sprintf("0.2.%d", suffix%10000),
		Channel:            release.ChannelPilot,
		ReleasedAt:         now,
		SignerKeyID:        "r1",
		Verified:           true,
		AndroidPackage:     "id.cendoryx.agent",
		AndroidVersionCode: maxCode + 1,
		AndroidVersionName: "0.2.0",
		AndroidSigChecksum: "pgtestsum",
		Manifest:           []byte(`{"version":"0.2.0"}`),
		Artifacts:          []release.ArtifactSpec{{OS: "android", Arch: "universal", Kind: "apk", Filename: "agent.apk", SizeBytes: 123, SHA256: strings.Repeat("a", 64)}},
		StorageRelDir:      "cendoryx/0.2.0",
		UploadedBy:         op.Email,
	}, "operator", op.ID, op.Email, now)
	if err != nil {
		t.Fatalf("CreateRelease: %v", err)
	}
	if _, err := st.CreateRelease(ctx, ReleaseRecord{
		Product:            release.ProductCendoryx,
		Version:            fmt.Sprintf("0.2.%d-bad", suffix%10000),
		Channel:            release.ChannelPilot,
		ReleasedAt:         now,
		SignerKeyID:        "r1",
		Verified:           true,
		AndroidPackage:     "id.cendoryx.agent",
		AndroidVersionCode: maxCode + 1,
		AndroidVersionName: "0.2.1-bad",
		AndroidSigChecksum: "pgtestsum",
		Manifest:           []byte(`{"version":"0.2.1-bad"}`),
		Artifacts:          []release.ArtifactSpec{{OS: "android", Arch: "universal", Kind: "apk", Filename: "agent.apk", SizeBytes: 123, SHA256: strings.Repeat("a", 64)}},
		StorageRelDir:      "cendoryx/0.2.1-bad",
		UploadedBy:         op.Email,
	}, "operator", op.ID, op.Email, now); !errors.Is(err, ErrVersionCodeRegression) {
		t.Fatalf("regress CreateRelease = %v, want ErrVersionCodeRegression", err)
	}
	if gotRel, err := st.GetRelease(ctx, rel1.ID); err != nil || gotRel.ID != rel1.ID || len(gotRel.Artifacts) != 1 {
		t.Fatalf("GetRelease = %+v, %v", gotRel, err)
	}

	// Fase 3 fleet controls in PGStore: promote, yank, unyank, installation pin.
	if promRel, err := st.PromoteRelease(ctx, rel1.ID, release.ChannelStable, op.Email); err != nil || promRel.EffectiveChannel != release.ChannelStable {
		t.Fatalf("PromoteRelease = %+v, %v", promRel, err)
	}
	if yankRel, err := st.YankRelease(ctx, rel1.ID, "pg yank test", op.Email, now); err != nil || yankRel.YankedAt == nil {
		t.Fatalf("YankRelease = %+v, %v", yankRel, err)
	}
	if unyankRel, err := st.UnyankRelease(ctx, rel1.ID, op.Email); err != nil || unyankRel.YankedAt != nil {
		t.Fatalf("UnyankRelease = %+v, %v", unyankRel, err)
	}
	if pinnedInst, err := st.SetInstallationPin(ctx, inst.ID, "0.2.0", op.Email); err != nil || pinnedInst.PinnedVersion != "0.2.0" {
		t.Fatalf("SetInstallationPin = %+v, %v", pinnedInst, err)
	}
	if unpinnedInst, err := st.SetInstallationPin(ctx, inst.ID, "", op.Email); err != nil || unpinnedInst.PinnedVersion != "" {
		t.Fatalf("SetInstallationPin(unpin) = %+v, %v", unpinnedInst, err)
	}
}
