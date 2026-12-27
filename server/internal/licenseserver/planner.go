package licenseserver

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/license"
)

// PlanError is a deterministic domain/HTTP error returned by PlanChange and Store
// execution methods so handlers can map conflict and validation codes uniformly.
type PlanError struct {
	HTTPCode int
	Code     string
	Message  string
	Plan     *LicensePlan
}

func (e *PlanError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return e.Code
}

// PlanRequest describes an operator's proposed change to an installation's license set.
type PlanRequest struct {
	Action               string `json:"action"` // new | renew | seats | edition | trial | void | convert
	PackageID            string `json:"package_id,omitempty"`
	Seats                *int   `json:"seats,omitempty"`
	Edition              string `json:"edition,omitempty"`
	Term                 string `json:"term,omitempty"`
	Months               *int   `json:"months,omitempty"`
	AddMonths            *int   `json:"add_months,omitempty"`
	MaintenanceMonths    *int   `json:"maintenance_months,omitempty"`
	ExpectedSequence     *int64 `json:"expected_sequence,omitempty"`
	ExpectedPlanHash     string `json:"expected_plan_hash,omitempty"`
	AcknowledgeDowngrade bool   `json:"acknowledge_downgrade,omitempty"`
	ConfirmConversion    bool   `json:"confirm_conversion,omitempty"`
	Reason               string `json:"reason,omitempty"`
	Kind                 string `json:"kind,omitempty"` // legacy compatibility ("trial" | "")

	// replaceBase lets a "new" plan replace the active base in the same set (offline
	// re-issue across term families); without it an active base still refuses "new".
	replaceBase bool
}

// PlanInput supplies the locked/current installation state to the pure PlanChange function.
type PlanInput struct {
	Now             time.Time
	InstallationID  string
	SupportsV3      bool
	LastSequence    int64
	MDMSequence     *int64
	TrialUsedAt     *time.Time
	DevicesUsed     int
	Revoked         bool
	LegacyV2        *IssuedLicense
	CurrentSet      *LicenseSetRecord
	ActivePackages  []LicensePackageRecord
	EndedPackageIDs map[string]bool
	HasAnyHistory   bool
}

// PlanSummaryState captures effective entitlement before or after a proposed change.
type PlanSummaryState struct {
	SeatsTotal       int        `json:"seats_total"`
	Edition          string     `json:"edition"`
	State            string     `json:"state"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
	MaintenanceUntil *time.Time `json:"maintenance_until,omitempty"`
	DevicesUsed      int        `json:"devices_used"`
	OverCapacity     bool       `json:"over_capacity"`
	WritesBlocked    bool       `json:"writes_blocked"`
	Grace            bool       `json:"grace"`
}

// PlanGraceForfeited describes whether converting a v2 license in grace forfeits remaining grace.
type PlanGraceForfeited struct {
	Applies bool       `json:"applies"`
	Until   *time.Time `json:"until,omitempty"`
	Reason  string     `json:"reason,omitempty"`
}

// PlanDowngrade details seat or edition reductions and lost features.
type PlanDowngrade struct {
	Seats                        bool     `json:"seats"`
	Edition                      bool     `json:"edition"`
	RemovedFeatures              []string `json:"removed_features"`
	BecomesReadOnlyWithoutAction bool     `json:"becomes_read_only_without_action"`
}

// PlanWarning is one operator-facing impact notice produced by PlanChange.
type PlanWarning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type legacyV2PlanSpec struct {
	Seats             int
	Edition           string
	Term              string
	Months            int
	MaintenanceMonths int
	Kind              string
	ExpiresAt         *time.Time
	MaintenanceUntil  *time.Time
}

// LicensePlan is the shared preview and execution plan (ADR 0066 §5.2).
type LicensePlan struct {
	Action         string              `json:"action"`
	SequenceBefore int64               `json:"sequence_before"`
	SequenceAfter  int64               `json:"sequence_after"`
	FormatBefore   int                 `json:"format_before"`
	FormatAfter    int                 `json:"format_after"`
	LegacyMDM      bool                `json:"legacy_mdm"`
	PlanHash       string              `json:"plan_hash"`
	Before         PlanSummaryState    `json:"before"`
	After          PlanSummaryState    `json:"after"`
	GraceForfeited PlanGraceForfeited  `json:"grace_forfeited"`
	Downgrade      PlanDowngrade       `json:"downgrade"`
	Requires       []string            `json:"requires"`
	Warnings       []PlanWarning       `json:"warnings"`
	PackagesBefore []PackageStatusView `json:"packages_before"`
	PackagesAfter  []PackageStatusView `json:"packages_after"`

	// Execution directives used inside the Store transaction (omitted from JSON).
	nextPackages        []license.Package
	upsertPackages      []license.Package
	endedPackageIDs     []string
	endedReason         string
	targetPackageBefore *LicensePackageRecord
	targetPackageAfter  *license.Package
	legacyV2            *legacyV2PlanSpec
	setReason           string
}

// trackedPlanFeatures are the features that differ per edition (license.HasFeature).
var trackedPlanFeatures = []string{"kiosk_multi", "app_catalog", "web_filter", "shift_mode", "oem_config", "location", "file_push", "export", "windows_agent", "remote_view", "geofence"}

// PlanChange is the single pure planner shared by POST /license-plan and execution routes
// (ADR 0066 §5.1-5.2). It performs zero I/O and returns exact deterministic entitlement effects.
func PlanChange(in PlanInput, req PlanRequest) (LicensePlan, error) {
	now := in.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	instID := ids.Normalize(in.InstallationID)
	currentSeq := in.LastSequence
	if in.MDMSequence != nil && *in.MDMSequence > currentSeq {
		currentSeq = *in.MDMSequence
	}

	action := strings.TrimSpace(req.Action)
	legacyImplicit := false
	if action == "" {
		if req.Kind == LicenseKindTrial {
			action = "trial"
		} else if !in.SupportsV3 {
			legacyImplicit = true
			action = "new"
		} else {
			return LicensePlan{}, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: "action is required (new, renew, seats, edition, or trial)"}
		}
	}
	switch action {
	case "new", "renew", "seats", "edition", "trial", "void", "convert":
	default:
		return LicensePlan{}, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: "unsupported action"}
	}

	formatBefore, beforeState, pkgsBefore, v2Payload, activePkgs := evaluateBeforeState(in, now)
	formatAfter := license.SetFormatVersion
	if !in.SupportsV3 {
		formatAfter = 2
	}

	plan := LicensePlan{
		Action:         action,
		SequenceBefore: currentSeq,
		SequenceAfter:  currentSeq + 1,
		FormatBefore:   formatBefore,
		FormatAfter:    formatAfter,
		LegacyMDM:      !in.SupportsV3,
		Before:         beforeState,
		Downgrade: PlanDowngrade{
			RemovedFeatures: []string{},
		},
		Requires:       []string{},
		Warnings:       []PlanWarning{},
		PackagesBefore: pkgsBefore,
		PackagesAfter:  []PackageStatusView{},
	}

	if req.ExpectedSequence != nil && *req.ExpectedSequence != currentSeq {
		return plan, &PlanError{
			HTTPCode: http.StatusConflict,
			Code:     "sequence_conflict",
			Message:  fmt.Sprintf("license sequence changed (expected %d, current %d); reload preview", *req.ExpectedSequence, currentSeq),
			Plan:     &plan,
		}
	}

	activeBase := findActivePackageByKind(activePkgs, license.PackageKindBase)
	activeEdition := findActivePackageByKind(activePkgs, license.PackageKindEdition)
	activeTrial := findActivePackageByKind(activePkgs, license.PackageKindTrial)

	var nextPkgs []license.Package
	switch action {
	case "trial":
		if in.TrialUsedAt != nil {
			return plan, &PlanError{HTTPCode: http.StatusConflict, Code: "trial_not_allowed", Message: "trial has already been used for this installation"}
		}
		if len(activePkgs) > 0 || in.LegacyV2 != nil || in.CurrentSet != nil || in.HasAnyHistory {
			return plan, &PlanError{HTTPCode: http.StatusConflict, Code: "trial_not_allowed", Message: "trial is only allowed once for an installation with no prior or active license"}
		}
		seats := derefInt(req.Seats)
		if seats < 1 || seats > 1_000_000 {
			return plan, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: "seats must be between 1 and 1000000"}
		}
		exp := now.AddDate(0, 1, 0)
		pkg := license.Package{
			PackageID: newUUIDString(),
			Kind:      license.PackageKindTrial,
			Seats:     seats,
			Edition:   "essential",
			Term:      "monthly",
			IssuedAt:  now,
			ExpiresAt: &exp,
		}
		nextPkgs = []license.Package{pkg}
		plan.upsertPackages = []license.Package{pkg}
		plan.setReason = "trial"
		if !in.SupportsV3 {
			plan.legacyV2 = &legacyV2PlanSpec{
				Seats: seats, Edition: "essential", Term: "monthly", Months: 1, Kind: LicenseKindTrial, ExpiresAt: &exp,
			}
		}

	case "new":
		if !in.SupportsV3 {
			if !legacyImplicit && len(activePkgs) >= 1 && (activeBase != nil || activeEdition != nil) && (beforeState.State == "valid" || beforeState.State == "grace") {
				return plan, &PlanError{HTTPCode: http.StatusConflict, Code: "legacy_mdm_single_package", Message: "MDM instalasi ini < 0.3.0; hanya satu paket diizinkan"}
			}
		} else if activeBase != nil && !req.replaceBase {
			return plan, &PlanError{HTTPCode: http.StatusConflict, Code: "base_already_exists", Message: "instalasi sudah memiliki paket dasar; gunakan Perpanjang atau Void terlebih dahulu"}
		}
		seats := derefInt(req.Seats)
		edition := strings.TrimSpace(req.Edition)
		term := strings.TrimSpace(req.Term)
		pkg, v2spec, err := buildNewTermPackage(license.PackageKindBase, seats, edition, term, req.Months, req.MaintenanceMonths, now)
		if err != nil {
			return plan, err
		}
		if activeEdition != nil && license.EditionRank(activeEdition.Edition) <= license.EditionRank(pkg.Edition) {
			return plan, &PlanError{HTTPCode: http.StatusConflict, Code: "edition_package_conflict", Message: "paket edisi aktif harus lebih tinggi dari edisi paket dasar"}
		}
		if activeTrial != nil {
			plan.endedPackageIDs = append(plan.endedPackageIDs, activeTrial.PackageID)
			plan.endedReason = "trial_superseded"
		}
		if !in.SupportsV3 && activeBase != nil {
			// Legacy implicit replacement updates the single base package in place so its row remains unique.
			pkg.PackageID = activeBase.PackageID
		}
		if req.replaceBase && activeBase != nil {
			cpBefore := packageRecordFromLicensePkg(instID, *activeBase, now)
			plan.targetPackageBefore = &cpBefore
			plan.endedPackageIDs = append(plan.endedPackageIDs, activeBase.PackageID)
			plan.endedReason = "void"
		}
		nextPkgs = replaceOrAppendPackages(activePkgs, pkg, plan.endedPackageIDs)
		cpAfter := pkg
		if req.replaceBase && activeBase != nil {
			plan.targetPackageAfter = &cpAfter
		}
		plan.upsertPackages = []license.Package{pkg}
		plan.setReason = "issue"
		if !in.SupportsV3 {
			plan.legacyV2 = v2spec
		}

	case "seats":
		if !in.SupportsV3 {
			if len(activePkgs) >= 1 {
				return plan, &PlanError{HTTPCode: http.StatusConflict, Code: "legacy_mdm_single_package", Message: "MDM instalasi ini < 0.3.0; hanya satu paket diizinkan"}
			}
			return plan, &PlanError{HTTPCode: http.StatusConflict, Code: "base_required", Message: "paket dasar aktif diperlukan sebelum menambah paket seat"}
		}
		if activeBase == nil || !license.PackageCounted(*activeBase, now) {
			return plan, &PlanError{HTTPCode: http.StatusConflict, Code: "base_required", Message: "paket dasar aktif diperlukan sebelum menambah paket seat"}
		}
		if len(activePkgs)+1 > license.SetMaxPackages {
			return plan, &PlanError{HTTPCode: http.StatusConflict, Code: "max_packages_exceeded", Message: fmt.Sprintf("maksimal %d paket per instalasi", license.SetMaxPackages)}
		}
		seats := derefInt(req.Seats)
		ed := beforeState.Edition
		if !license.Editions[ed] {
			ed = activeBase.Edition
		}
		pkg, _, err := buildNewTermPackage(license.PackageKindSeats, seats, ed, strings.TrimSpace(req.Term), req.Months, req.MaintenanceMonths, now)
		if err != nil {
			return plan, err
		}
		nextPkgs = replaceOrAppendPackages(activePkgs, pkg, nil)
		plan.upsertPackages = []license.Package{pkg}
		plan.setReason = "add_package"

	case "edition":
		if !in.SupportsV3 {
			if len(activePkgs) >= 1 {
				return plan, &PlanError{HTTPCode: http.StatusConflict, Code: "legacy_mdm_single_package", Message: "MDM instalasi ini < 0.3.0; hanya satu paket diizinkan"}
			}
			return plan, &PlanError{HTTPCode: http.StatusConflict, Code: "base_required", Message: "paket dasar aktif diperlukan sebelum menambah paket edisi"}
		}
		if activeBase == nil || !license.PackageCounted(*activeBase, now) {
			return plan, &PlanError{HTTPCode: http.StatusConflict, Code: "base_required", Message: "paket dasar aktif diperlukan sebelum menambah paket edisi"}
		}
		if activeEdition != nil {
			return plan, &PlanError{HTTPCode: http.StatusConflict, Code: "edition_package_exists", Message: "paket edisi sudah ada; gunakan Perpanjang untuk mengubahnya"}
		}
		if len(activePkgs)+1 > license.SetMaxPackages {
			return plan, &PlanError{HTTPCode: http.StatusConflict, Code: "max_packages_exceeded", Message: fmt.Sprintf("maksimal %d paket per instalasi", license.SetMaxPackages)}
		}
		edition := strings.TrimSpace(req.Edition)
		if !license.Editions[edition] {
			return plan, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: "edition is required"}
		}
		if license.EditionRank(edition) <= license.EditionRank(activeBase.Edition) {
			return plan, &PlanError{HTTPCode: http.StatusBadRequest, Code: "edition_not_above_base", Message: "edisi paket tambahan harus lebih tinggi dari edisi paket dasar"}
		}
		pkg, _, err := buildNewTermPackage(license.PackageKindEdition, 1, edition, strings.TrimSpace(req.Term), req.Months, req.MaintenanceMonths, now)
		if err != nil {
			return plan, err
		}
		nextPkgs = replaceOrAppendPackages(activePkgs, pkg, nil)
		plan.upsertPackages = []license.Package{pkg}
		plan.setReason = "upgrade"

	case "renew":
		target, err := selectRenewTarget(activePkgs, in.EndedPackageIDs, req.PackageID)
		if err != nil {
			return plan, err
		}
		updatedPkg, v2spec, err := planRenewPackage(target, activeBase, activeEdition, req, in.SupportsV3, now)
		if err != nil {
			return plan, err
		}
		cpBefore := packageRecordFromLicensePkg(instID, target, now)
		plan.targetPackageBefore = &cpBefore
		cpAfter := updatedPkg
		plan.targetPackageAfter = &cpAfter
		nextPkgs = replaceOrAppendPackages(activePkgs, updatedPkg, nil)
		plan.upsertPackages = []license.Package{updatedPkg}
		plan.setReason = "renew"
		if !in.SupportsV3 {
			plan.legacyV2 = v2spec
		}

	case "void":
		targetID := ids.Normalize(req.PackageID)
		if targetID == "" {
			return plan, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: "package_id is required"}
		}
		var found *license.Package
		for i := range activePkgs {
			if activePkgs[i].PackageID == targetID {
				cp := activePkgs[i]
				found = &cp
				break
			}
		}
		if found == nil {
			if in.EndedPackageIDs[targetID] {
				return plan, &PlanError{HTTPCode: http.StatusConflict, Code: "package_voided", Message: "package has already been voided"}
			}
			return plan, &PlanError{HTTPCode: http.StatusNotFound, Code: "not_found", Message: "package not found"}
		}
		cpBefore := packageRecordFromLicensePkg(instID, *found, now)
		plan.targetPackageBefore = &cpBefore
		plan.endedPackageIDs = []string{found.PackageID}
		plan.endedReason = "void"
		plan.setReason = "void"
		for _, p := range activePkgs {
			if p.PackageID != found.PackageID {
				nextPkgs = append(nextPkgs, p)
			}
		}
		if len(nextPkgs) == 0 {
			plan.Warnings = append(plan.Warnings, PlanWarning{
				Code:    "last_package_voided",
				Message: "Void paket terakhir membuat instalasi tanpa lisensi aktif — dashboard MDM akan masuk mode baca-saja.",
			})
		}

	case "convert":
		if !in.SupportsV3 {
			return plan, &PlanError{HTTPCode: http.StatusConflict, Code: "legacy_mdm_single_package", Message: "MDM instalasi ini belum mendukung format v3"}
		}
		if formatBefore != 2 || v2Payload == nil {
			return plan, &PlanError{HTTPCode: http.StatusConflict, Code: "already_v3", Message: "instalasi tidak berada pada artefak v2 untuk dikonversi"}
		}
		nextPkgs = append([]license.Package(nil), activePkgs...)
		if len(nextPkgs) == 0 {
			nextPkgs = []license.Package{license.LegacyV2Package(*v2Payload)}
		}
		plan.setReason = "convert_v3"
	}

	nextPkgs = sortCanonicalPackages(nextPkgs)
	plan.nextPackages = nextPkgs

	// Evaluate After state.
	if !in.SupportsV3 {
		if action == "void" && len(nextPkgs) == 0 {
			plan.After = PlanSummaryState{
				SeatsTotal: 0, Edition: "essential", State: "revoked",
				DevicesUsed: in.DevicesUsed, OverCapacity: false, WritesBlocked: true,
			}
		} else if plan.legacyV2 != nil {
			lp := license.Payload{
				FormatVersion: 2, InstanceID: instID, KeyID: "k1",
				Seats: plan.legacyV2.Seats, Edition: plan.legacyV2.Edition, Term: plan.legacyV2.Term,
				IssuedAt: now, ExpiresAt: plan.legacyV2.ExpiresAt, MaintenanceUntil: plan.legacyV2.MaintenanceUntil,
			}
			st := lp.Evaluate(now, true)
			stateStr := "valid"
			if st == license.StateGrace {
				stateStr = "grace"
			} else if st == license.StateExpired {
				stateStr = "expired"
			}
			plan.After = PlanSummaryState{
				SeatsTotal:       lp.Seats,
				Edition:          lp.Edition,
				State:            stateStr,
				ExpiresAt:        utcTimePtr(lp.ExpiresAt),
				MaintenanceUntil: utcTimePtr(lp.MaintenanceUntil),
				DevicesUsed:      in.DevicesUsed,
				OverCapacity:     in.DevicesUsed > lp.Seats,
				WritesBlocked:    st == license.StateExpired,
				Grace:            st == license.StateGrace,
			}
			plan.PackagesAfter = projectV2Packages(nextPkgs, lp, now)
		}
	} else {
		synthSet := license.Set{
			FormatVersion:          license.SetFormatVersion,
			SetID:                  instID,
			InstanceKeyFingerprint: strings.Repeat("0", 64),
			KeyID:                  "k1",
			Sequence:               plan.SequenceAfter,
			IssuedAt:               now,
			Packages:               nextPkgs,
		}
		agg := license.AggregateSet(synthSet, now)
		st := "expired"
		if agg.State == license.StateValid {
			st = "valid"
		} else if action == "void" && len(nextPkgs) == 0 {
			st = "revoked"
		}
		plan.After = PlanSummaryState{
			SeatsTotal:       agg.SeatsTotal,
			Edition:          agg.Edition,
			State:            st,
			ExpiresAt:        utcTimePtr(agg.ExpiresAt),
			MaintenanceUntil: utcTimePtr(agg.MaintenanceUntil),
			DevicesUsed:      in.DevicesUsed,
			OverCapacity:     agg.OverCapacity(in.DevicesUsed),
			WritesBlocked:    st == "revoked" || agg.WriteBlocked(in.DevicesUsed),
			Grace:            false,
		}
		for _, ps := range agg.Packages {
			plan.PackagesAfter = append(plan.PackagesAfter, PackageStatusView{
				PackageID: ps.Package.PackageID, Kind: ps.Package.Kind, Seats: ps.Package.Seats,
				Edition: ps.Package.Edition, Term: ps.Package.Term, IssuedAt: ps.Package.IssuedAt,
				ExpiresAt: ps.Package.ExpiresAt, MaintenanceUntil: ps.Package.MaintenanceUntil,
				Counted: ps.Counted, Status: ps.Status, DaysLeft: ps.DaysLeft,
			})
		}
	}

	// Check v2 -> v3 grace forfeiture (ADR 0066 §3.7 & §5.2).
	if formatBefore == 2 && formatAfter == 3 && v2Payload != nil {
		if until := license.LegacyGraceForfeitedUntil(*v2Payload, now); until != nil {
			expStr := ""
			if v2Payload.ExpiresAt != nil {
				expStr = v2Payload.ExpiresAt.UTC().Format("2006-01-02")
			}
			untilStr := until.UTC().Format("2006-01-02")
			reason := fmt.Sprintf("Lisensi v2 berakhir %s dan masih dalam masa tenggang sampai %s. Setelah konversi ke format v3, masa tenggang tidak berlaku: status menjadi kedaluwarsa dan dashboard masuk baca-saja sampai paket diperpanjang.", expStr, untilStr)
			plan.GraceForfeited = PlanGraceForfeited{
				Applies: true,
				Until:   until,
				Reason:  reason,
			}
			plan.Warnings = append(plan.Warnings, PlanWarning{Code: "grace_forfeited", Message: reason})
			plan.Requires = append(plan.Requires, "confirm_conversion")
		}
	}

	// Check downgrade confirmation (ADR 0066 §5.1 rule 8 & §5.2). A "new" plan that
	// replaces the base (offline re-issue across term families) is a downgrade check too.
	if (action == "renew" || req.replaceBase) && plan.targetPackageBefore != nil && plan.targetPackageBefore.Kind != license.PackageKindTrial {
		var seatDown, edDown bool
		if (!in.SupportsV3 || plan.GraceForfeited.Applies) && plan.targetPackageAfter != nil {
			seatDown = plan.targetPackageAfter.Seats < plan.targetPackageBefore.Seats
			edDown = license.EditionRank(plan.targetPackageAfter.Edition) < license.EditionRank(plan.targetPackageBefore.Edition)
		} else {
			seatDown = plan.After.SeatsTotal < plan.Before.SeatsTotal
			edDown = license.EditionRank(plan.After.Edition) < license.EditionRank(plan.Before.Edition)
		}
		if seatDown || edDown {
			plan.Downgrade.Seats = seatDown
			plan.Downgrade.Edition = edDown
			if plan.After.State == "valid" && in.DevicesUsed > plan.After.SeatsTotal {
				plan.Downgrade.BecomesReadOnlyWithoutAction = true
				plan.Warnings = append(plan.Warnings, PlanWarning{
					Code:    "over_capacity",
					Message: fmt.Sprintf("Total seat baru (%d) lebih kecil dari perangkat aktif (%d): dashboard MDM akan masuk mode baca-saja sampai perangkat di-retire atau seat ditambah.", plan.After.SeatsTotal, in.DevicesUsed),
				})
			}
			plan.Requires = append(plan.Requires, "acknowledge_downgrade")
		}
	}
	// Every action reports what gets locked, a cancel included: the operator reads it
	// before confirming.
	for _, feat := range trackedPlanFeatures {
		if license.HasFeature(plan.Before.Edition, feat) && !license.HasFeature(plan.After.Edition, feat) {
			plan.Downgrade.RemovedFeatures = append(plan.Downgrade.RemovedFeatures, feat)
		}
	}
	if plan.After.State == "valid" && plan.After.OverCapacity && !plan.Downgrade.BecomesReadOnlyWithoutAction && formatAfter == 3 {
		plan.Warnings = append(plan.Warnings, PlanWarning{
			Code:    "over_capacity",
			Message: fmt.Sprintf("Total seat (%d) lebih kecil dari perangkat aktif (%d): dashboard MDM berada di mode baca-saja.", plan.After.SeatsTotal, in.DevicesUsed),
		})
	}

	plan.PlanHash = computePlanHash(plan)
	return plan, nil
}

func evaluateBeforeState(in PlanInput, now time.Time) (formatBefore int, before PlanSummaryState, pkgsBefore []PackageStatusView, v2Payload *license.Payload, activePkgs []license.Package) {
	pkgsBefore = []PackageStatusView{}
	before = PlanSummaryState{
		Edition:     "essential",
		State:       "unlicensed",
		DevicesUsed: in.DevicesUsed,
	}

	// Copy active package projection rows into license.Package list.
	for _, r := range in.ActivePackages {
		if r.EndedAt != nil {
			continue
		}
		activePkgs = append(activePkgs, license.Package{
			PackageID:        ids.Normalize(r.ID),
			Kind:             r.Kind,
			Seats:            r.Seats,
			Edition:          r.Edition,
			Term:             r.Term,
			IssuedAt:         r.IssuedAt.UTC(),
			ExpiresAt:        utcTimePtr(r.ExpiresAt),
			MaintenanceUntil: utcTimePtr(r.MaintenanceUntil),
		})
	}

	if in.CurrentSet != nil && in.CurrentSet.FormatVersion >= license.SetFormatVersion {
		formatBefore = license.SetFormatVersion
		if s, err := decodeStoredSet(in.CurrentSet.SignedFile); err == nil {
			// Use the signed set packages as authoritative when activePkgs is empty/out of sync.
			if len(activePkgs) == 0 && len(s.Packages) > 0 {
				activePkgs = append([]license.Package(nil), s.Packages...)
			}
			agg := license.AggregateSet(s, now)
			st := "expired"
			if agg.State == license.StateValid {
				st = "valid"
			}
			before = PlanSummaryState{
				SeatsTotal:       agg.SeatsTotal,
				Edition:          agg.Edition,
				State:            st,
				ExpiresAt:        utcTimePtr(agg.ExpiresAt),
				MaintenanceUntil: utcTimePtr(agg.MaintenanceUntil),
				DevicesUsed:      in.DevicesUsed,
				OverCapacity:     agg.OverCapacity(in.DevicesUsed),
				WritesBlocked:    agg.WriteBlocked(in.DevicesUsed),
				Grace:            false,
			}
			if pv, perr := ProjectPackages(in.CurrentSet, now); perr == nil {
				pkgsBefore = pv
			}
			return formatBefore, before, pkgsBefore, nil, activePkgs
		}
	}

	if in.Revoked {
		formatBefore = 2
		before.State = "revoked"
		before.WritesBlocked = true
		return formatBefore, before, pkgsBefore, nil, activePkgs
	}

	if in.LegacyV2 != nil && in.LegacyV2.RevokedAt == nil {
		var f license.File
		if len(in.LegacyV2.SignedFile) > 0 && json.Unmarshal(in.LegacyV2.SignedFile, &f) == nil && f.License.Edition != "" {
			lp := f.License
			v2Payload = &lp
		} else {
			lp := license.Payload{
				FormatVersion: 2, InstanceID: ids.Normalize(in.InstallationID), KeyID: in.LegacyV2.KeyID,
				Seats: in.LegacyV2.Seats, Edition: in.LegacyV2.Edition, Term: in.LegacyV2.Term,
				IssuedAt: in.LegacyV2.IssuedAt.UTC(), ExpiresAt: utcTimePtr(in.LegacyV2.ExpiresAt), MaintenanceUntil: utcTimePtr(in.LegacyV2.MaintenanceUntil),
			}
			v2Payload = &lp
		}
	} else if in.CurrentSet != nil && in.CurrentSet.FormatVersion == 2 {
		var f license.File
		if json.Unmarshal(in.CurrentSet.SignedFile, &f) == nil && f.License.Edition != "" {
			lp := f.License
			v2Payload = &lp
		}
	}

	if v2Payload != nil {
		formatBefore = 2
		if len(activePkgs) == 0 {
			pkg := license.LegacyV2Package(*v2Payload)
			if in.LegacyV2 != nil && in.LegacyV2.Kind == LicenseKindTrial {
				pkg.Kind = license.PackageKindTrial
				pkg.Edition = "essential"
				pkg.Term = "monthly"
			}
			activePkgs = []license.Package{pkg}
		}
		st := v2Payload.Evaluate(now, true)
		stateStr := "valid"
		seats := v2Payload.Seats
		switch st {
		case license.StateGrace:
			stateStr = "grace"
		case license.StateExpired:
			stateStr = "expired"
			seats = 0
		}
		before = PlanSummaryState{
			SeatsTotal:       seats,
			Edition:          v2Payload.Edition,
			State:            stateStr,
			ExpiresAt:        utcTimePtr(v2Payload.ExpiresAt),
			MaintenanceUntil: utcTimePtr(v2Payload.MaintenanceUntil),
			DevicesUsed:      in.DevicesUsed,
			OverCapacity:     in.DevicesUsed > v2Payload.Seats,
			WritesBlocked:    st == license.StateExpired,
			Grace:            st == license.StateGrace,
		}
		pkgsBefore = projectV2Packages(activePkgs, *v2Payload, now)
		return formatBefore, before, pkgsBefore, v2Payload, activePkgs
	}

	before.WritesBlocked = true
	return 0, before, pkgsBefore, nil, activePkgs
}

func projectV2Packages(pkgs []license.Package, lp license.Payload, now time.Time) []PackageStatusView {
	out := make([]PackageStatusView, 0, len(pkgs))
	st := lp.Evaluate(now, true)
	counted := st == license.StateValid || st == license.StateGrace
	status := license.PackageStatusExpired
	if counted {
		status = license.PackageStatusActive
	}
	for _, pkg := range pkgs {
		var days *int
		if counted && pkg.ExpiresAt != nil {
			d := int(pkg.ExpiresAt.UTC().Sub(now.UTC()) / (24 * time.Hour))
			if d < 0 {
				d = 0
			}
			days = &d
		}
		out = append(out, PackageStatusView{
			PackageID: pkg.PackageID, Kind: pkg.Kind, Seats: pkg.Seats, Edition: pkg.Edition, Term: pkg.Term,
			IssuedAt: pkg.IssuedAt, ExpiresAt: pkg.ExpiresAt, MaintenanceUntil: pkg.MaintenanceUntil,
			Counted: counted, Status: status, DaysLeft: days, LegacyV2: true,
		})
	}
	return out
}

func buildNewTermPackage(kind string, seats int, edition, term string, monthsPtr, maintMonthsPtr *int, now time.Time) (license.Package, *legacyV2PlanSpec, error) {
	if seats < 1 || seats > 1_000_000 {
		return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: "seats must be 1..1000000"}
	}
	if !license.Editions[edition] {
		return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: fmt.Sprintf("unknown edition %q", edition)}
	}
	if !license.Terms[term] {
		return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: fmt.Sprintf("unknown term %q", term)}
	}
	pkg := license.Package{
		PackageID: newUUIDString(),
		Kind:      kind,
		Seats:     seats,
		Edition:   edition,
		Term:      term,
		IssuedAt:  now,
	}
	v2 := &legacyV2PlanSpec{Seats: seats, Edition: edition, Term: term}
	if term == "perpetual" {
		mm := derefInt(maintMonthsPtr)
		if mm < 0 || mm > 120 {
			return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: "maintenance_months must be between 1 and 120"}
		}
		if mm == 0 {
			mm = 12
		}
		m := now.AddDate(0, mm, 0)
		pkg.MaintenanceUntil = &m
		v2.MaintenanceMonths = mm
		v2.MaintenanceUntil = &m
	} else {
		m := derefInt(monthsPtr)
		if m < 0 || m > 120 {
			return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: "months must be between 1 and 120"}
		}
		if m == 0 {
			if term == "monthly" {
				m = 1
			} else {
				m = 12
			}
		}
		e := now.AddDate(0, m, 0)
		pkg.ExpiresAt = &e
		v2.Months = m
		v2.ExpiresAt = &e
	}
	return pkg, v2, nil
}

func selectRenewTarget(activePkgs []license.Package, endedIDs map[string]bool, rawID string) (license.Package, error) {
	targetID := ids.Normalize(rawID)
	if targetID != "" {
		for _, p := range activePkgs {
			if p.PackageID == targetID {
				return p, nil
			}
		}
		if endedIDs[targetID] {
			return license.Package{}, &PlanError{HTTPCode: http.StatusConflict, Code: "package_voided", Message: "package has already been voided"}
		}
		return license.Package{}, &PlanError{HTTPCode: http.StatusNotFound, Code: "not_found", Message: "package not found"}
	}
	if base := findActivePackageByKind(activePkgs, license.PackageKindBase); base != nil {
		return *base, nil
	}
	if trial := findActivePackageByKind(activePkgs, license.PackageKindTrial); trial != nil {
		return *trial, nil
	}
	return license.Package{}, &PlanError{HTTPCode: http.StatusConflict, Code: "base_required", Message: "no active base or trial package to renew"}
}

func planRenewPackage(target license.Package, activeBase, activeEdition *license.Package, req PlanRequest, supportsV3 bool, now time.Time) (license.Package, *legacyV2PlanSpec, error) {
	if req.AddMonths == nil && req.MaintenanceMonths == nil && req.Seats == nil && strings.TrimSpace(req.Edition) == "" {
		return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "no_change", Message: "minimal satu perubahan (add_months, maintenance_months, seats, atau edition) harus diisi"}
	}

	out := target
	out.IssuedAt = now

	// Trial -> paid base (ADR 0066 §5.1 rule 7).
	if target.Kind == license.PackageKindTrial {
		ed := strings.TrimSpace(req.Edition)
		if !license.Editions[ed] {
			return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: "edition is required when renewing trial into base"}
		}
		out.Kind = license.PackageKindBase
		out.Edition = ed
		if req.Seats != nil {
			if *req.Seats < 1 || *req.Seats > 1_000_000 {
				return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: "seats must be 1..1000000"}
			}
			out.Seats = *req.Seats
		}
		reqTerm := strings.TrimSpace(req.Term)
		if reqTerm == "perpetual" {
			if req.AddMonths != nil {
				return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: "add_months tidak berlaku untuk jangka permanen"}
			}
			if req.MaintenanceMonths == nil || *req.MaintenanceMonths < 1 || *req.MaintenanceMonths > 120 {
				return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: "maintenance_months (1..120) is required for perpetual"}
			}
			m := now.AddDate(0, *req.MaintenanceMonths, 0)
			out.Term = "perpetual"
			out.ExpiresAt = nil
			out.MaintenanceUntil = &m
			return out, &legacyV2PlanSpec{
				Seats: out.Seats, Edition: out.Edition, Term: "perpetual",
				MaintenanceMonths: *req.MaintenanceMonths, MaintenanceUntil: &m,
			}, nil
		}
		if reqTerm != "" && reqTerm != "monthly" && reqTerm != "annual" {
			return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: "invalid term"}
		}
		if req.AddMonths == nil || *req.AddMonths < 1 || *req.AddMonths > 120 {
			return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: "add_months (1..120) is required when converting trial to subscription"}
		}
		baseDate := now
		if target.ExpiresAt != nil && target.ExpiresAt.After(now) {
			baseDate = target.ExpiresAt.UTC()
		}
		newExp := baseDate.AddDate(0, *req.AddMonths, 0)
		cov := monthsCover(now, newExp)
		if !supportsV3 {
			newExp = now.AddDate(0, cov, 0)
		}
		out.Term = normalizedTermFromMonths(cov)
		out.ExpiresAt = &newExp
		out.MaintenanceUntil = nil
		return out, &legacyV2PlanSpec{
			Seats: out.Seats, Edition: out.Edition, Term: out.Term, Months: cov, ExpiresAt: &newExp,
		}, nil
	}

	// Non-trial renew: term family cannot switch (ADR 0066 §5.1 rule 4).
	if reqTerm := strings.TrimSpace(req.Term); reqTerm != "" {
		if !license.Terms[reqTerm] {
			return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: "invalid term"}
		}
		if (target.Term == "perpetual") != (reqTerm == "perpetual") {
			return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "term_change_not_allowed", Message: "tidak dapat mengubah keluarga jangka berjangka <-> permanen lewat renew"}
		}
	}

	// Seats (ADR 0066 §5.1 rule 5).
	if req.Seats != nil {
		if target.Kind == license.PackageKindEdition {
			return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "seats_not_editable", Message: "seat tidak dapat diubah untuk paket edisi"}
		}
		if *req.Seats < 1 || *req.Seats > 1_000_000 {
			return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: "seats must be 1..1000000"}
		}
		out.Seats = *req.Seats
	}

	// Edition (ADR 0066 §5.1 rule 6).
	if rawEd := strings.TrimSpace(req.Edition); rawEd != "" {
		if !license.Editions[rawEd] {
			return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: fmt.Sprintf("unknown edition %q", rawEd)}
		}
		if target.Kind == license.PackageKindSeats {
			return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "edition_not_editable", Message: "edisi tidak dapat diubah untuk paket seat tambahan"}
		}
		if target.Kind == license.PackageKindBase && activeEdition != nil {
			if license.EditionRank(activeEdition.Edition) <= license.EditionRank(rawEd) {
				return license.Package{}, nil, &PlanError{HTTPCode: http.StatusConflict, Code: "edition_package_conflict", Message: "paket edisi aktif tidak lagi lebih tinggi dari edisi base baru; void paket edisi terlebih dahulu"}
			}
		}
		if target.Kind == license.PackageKindEdition && activeBase != nil {
			if license.EditionRank(rawEd) <= license.EditionRank(activeBase.Edition) {
				return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "edition_not_above_base", Message: "edisi paket tambahan harus lebih tinggi dari edisi paket dasar"}
			}
		}
		out.Edition = rawEd
	}

	// Term extension (ADR 0066 §5.1 rule 4).
	if target.Term == "perpetual" {
		if req.AddMonths != nil {
			return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: "add_months tidak berlaku untuk paket permanen"}
		}
		if req.MaintenanceMonths != nil {
			if *req.MaintenanceMonths < 1 || *req.MaintenanceMonths > 120 {
				return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: "maintenance_months must be 1..120"}
			}
			baseDate := now
			if target.MaintenanceUntil != nil && target.MaintenanceUntil.After(now) {
				baseDate = target.MaintenanceUntil.UTC()
			}
			newMaint := baseDate.AddDate(0, *req.MaintenanceMonths, 0)
			if !supportsV3 {
				cov := monthsCover(now, newMaint)
				newMaint = now.AddDate(0, cov, 0)
				out.MaintenanceUntil = &newMaint
				return out, &legacyV2PlanSpec{
					Seats: out.Seats, Edition: out.Edition, Term: "perpetual",
					MaintenanceMonths: cov, MaintenanceUntil: &newMaint,
				}, nil
			}
			out.MaintenanceUntil = &newMaint
		} else if !supportsV3 {
			cov := 12
			if target.MaintenanceUntil != nil && target.MaintenanceUntil.After(now) {
				cov = monthsCover(now, *target.MaintenanceUntil)
			}
			newMaint := now.AddDate(0, cov, 0)
			out.MaintenanceUntil = &newMaint
			return out, &legacyV2PlanSpec{
				Seats: out.Seats, Edition: out.Edition, Term: "perpetual",
				MaintenanceMonths: cov, MaintenanceUntil: &newMaint,
			}, nil
		}
		return out, &legacyV2PlanSpec{
			Seats: out.Seats, Edition: out.Edition, Term: "perpetual",
			MaintenanceUntil: out.MaintenanceUntil,
		}, nil
	}

	if req.MaintenanceMonths != nil {
		return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: "maintenance_months hanya berlaku untuk paket permanen"}
	}
	if req.AddMonths != nil {
		if *req.AddMonths < 1 || *req.AddMonths > 120 {
			return license.Package{}, nil, &PlanError{HTTPCode: http.StatusBadRequest, Code: "invalid_request", Message: "add_months must be 1..120"}
		}
		baseDate := now
		if target.ExpiresAt != nil && target.ExpiresAt.After(now) {
			baseDate = target.ExpiresAt.UTC()
		}
		newExp := baseDate.AddDate(0, *req.AddMonths, 0)
		cov := monthsCover(now, newExp)
		if !supportsV3 {
			newExp = now.AddDate(0, cov, 0)
		}
		out.Term = normalizedTermFromMonths(cov)
		out.ExpiresAt = &newExp
		return out, &legacyV2PlanSpec{
			Seats: out.Seats, Edition: out.Edition, Term: out.Term, Months: cov, ExpiresAt: &newExp,
		}, nil
	}

	// Renew seats/edition only without extending expiry.
	cov := 1
	if target.ExpiresAt != nil && target.ExpiresAt.After(now) {
		cov = monthsCover(now, *target.ExpiresAt)
	}
	if !supportsV3 {
		newExp := now.AddDate(0, cov, 0)
		out.Term = normalizedTermFromMonths(cov)
		out.ExpiresAt = &newExp
		return out, &legacyV2PlanSpec{
			Seats: out.Seats, Edition: out.Edition, Term: out.Term, Months: cov, ExpiresAt: &newExp,
		}, nil
	}
	return out, nil, nil
}

func normalizedTermFromMonths(months int) string {
	if months >= 12 {
		return "annual"
	}
	return "monthly"
}

func monthsCover(now, target time.Time) int {
	n := now.UTC()
	t := target.UTC()
	for m := 1; m <= 120; m++ {
		if !n.AddDate(0, m, 0).Before(t) {
			return m
		}
	}
	return 120
}

func derefInt(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func findActivePackageByKind(pkgs []license.Package, kind string) *license.Package {
	for i := range pkgs {
		if pkgs[i].Kind == kind {
			cp := pkgs[i]
			return &cp
		}
	}
	return nil
}

func replaceOrAppendPackages(existing []license.Package, updated license.Package, removeIDs []string) []license.Package {
	remove := make(map[string]bool, len(removeIDs))
	for _, id := range removeIDs {
		remove[ids.Normalize(id)] = true
	}
	out := make([]license.Package, 0, len(existing)+1)
	replaced := false
	for _, p := range existing {
		if remove[p.PackageID] {
			continue
		}
		if p.PackageID == updated.PackageID {
			out = append(out, updated)
			replaced = true
		} else {
			out = append(out, p)
		}
	}
	if !replaced {
		out = append(out, updated)
	}
	return out
}

func sortCanonicalPackages(pkgs []license.Package) []license.Package {
	rank := func(kind string) int {
		switch kind {
		case license.PackageKindBase:
			return 0
		case license.PackageKindTrial:
			return 1
		case license.PackageKindSeats:
			return 2
		case license.PackageKindEdition:
			return 3
		default:
			return 4
		}
	}
	out := append([]license.Package(nil), pkgs...)
	sort.Slice(out, func(i, j int) bool {
		if ri, rj := rank(out[i].Kind), rank(out[j].Kind); ri != rj {
			return ri < rj
		}
		if !out[i].IssuedAt.Equal(out[j].IssuedAt) {
			return out[i].IssuedAt.Before(out[j].IssuedAt)
		}
		return out[i].PackageID < out[j].PackageID
	})
	return out
}

func packageRecordFromLicensePkg(instID string, p license.Package, now time.Time) LicensePackageRecord {
	return LicensePackageRecord{
		ID:               ids.Normalize(p.PackageID),
		InstallationID:   ids.Normalize(instID),
		Kind:             p.Kind,
		Seats:            p.Seats,
		Edition:          p.Edition,
		Term:             p.Term,
		IssuedAt:         p.IssuedAt.UTC(),
		ExpiresAt:        utcTimePtr(p.ExpiresAt),
		MaintenanceUntil: utcTimePtr(p.MaintenanceUntil),
		CreatedAt:        now.UTC(),
		UpdatedAt:        now.UTC(),
	}
}

// computePlanHash captures the structural entitlement outcome of a plan without wall-clock
// timestamps of newly created packages, so preview -> submit compares equal across think time
// while any real state drift (sequence, expiry boundary, devices_used, downgrade, grace)
// triggers 409 plan_changed.
func computePlanHash(plan LicensePlan) string {
	b, _ := json.Marshal(struct {
		Action         string   `json:"action"`
		SequenceBefore int64    `json:"sb"`
		SequenceAfter  int64    `json:"sa"`
		FormatBefore   int      `json:"fb"`
		FormatAfter    int      `json:"fa"`
		LegacyMDM      bool     `json:"lm"`
		BeforeState    string   `json:"bs"`
		BeforeSeats    int      `json:"bseats"`
		BeforeEdition  string   `json:"bed"`
		AfterState     string   `json:"as"`
		AfterSeats     int      `json:"aseats"`
		AfterEdition   string   `json:"aed"`
		AfterOverCap   bool     `json:"aoc"`
		AfterBlocked   bool     `json:"ab"`
		GraceApplies   bool     `json:"ga"`
		DownSeats      bool     `json:"ds"`
		DownEd         bool     `json:"de"`
		DownRO         bool     `json:"dro"`
		Requires       []string `json:"req"`
	}{
		Action:         plan.Action,
		SequenceBefore: plan.SequenceBefore,
		SequenceAfter:  plan.SequenceAfter,
		FormatBefore:   plan.FormatBefore,
		FormatAfter:    plan.FormatAfter,
		LegacyMDM:      plan.LegacyMDM,
		BeforeState:    plan.Before.State,
		BeforeSeats:    plan.Before.SeatsTotal,
		BeforeEdition:  plan.Before.Edition,
		AfterState:     plan.After.State,
		AfterSeats:     plan.After.SeatsTotal,
		AfterEdition:   plan.After.Edition,
		AfterOverCap:   plan.After.OverCapacity,
		AfterBlocked:   plan.After.WritesBlocked,
		GraceApplies:   plan.GraceForfeited.Applies,
		DownSeats:      plan.Downgrade.Seats,
		DownEd:         plan.Downgrade.Edition,
		DownRO:         plan.Downgrade.BecomesReadOnlyWithoutAction,
		Requires:       plan.Requires,
	})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:16])
}

// ComputeInstallationAggregate derives the installation's v3 aggregate (or v2 summary) at now.
func ComputeInstallationAggregate(inst Installation, latestSet *LicenseSetRecord, now time.Time) *InstallationAggregateView {
	if latestSet != nil && latestSet.FormatVersion >= license.SetFormatVersion {
		// An unreadable set has no aggregate: the older license records do not stand in for it.
		s, err := decodeStoredSet(latestSet.SignedFile)
		if err != nil {
			return nil
		}
		agg := license.AggregateSet(s, now)
		st := "expired"
		if agg.State == license.StateValid {
			st = "valid"
		}
		var lapsed *time.Time
		if st == "expired" && agg.SeatsTotal == 0 {
			for _, p := range s.Packages {
				if p.Kind != license.PackageKindEdition && p.ExpiresAt != nil && p.ExpiresAt.Before(now) &&
					(lapsed == nil || p.ExpiresAt.After(*lapsed)) {
					lapsed = utcTimePtr(p.ExpiresAt)
				}
			}
		}
		return &InstallationAggregateView{
			IssuedAt:         s.IssuedAt.UTC(),
			LapsedAt:         lapsed,
			SeatsTotal:       agg.SeatsTotal,
			Edition:          agg.Edition,
			State:            st,
			ExpiresAt:        utcTimePtr(agg.ExpiresAt),
			MaintenanceUntil: utcTimePtr(agg.MaintenanceUntil),
			DevicesUsed:      inst.DeviceCount,
			OverCapacity:     agg.OverCapacity(inst.DeviceCount),
			WritesBlocked:    agg.WriteBlocked(inst.DeviceCount),
		}
	}
	if inst.LatestLicense != nil {
		st := computeAuthoritativeLicenseState(inst.LatestLicense, now)
		seats := inst.LatestLicense.Seats
		if st == "revoked" || st == "expired" {
			seats = 0
		}
		return &InstallationAggregateView{
			SeatsTotal:       seats,
			Edition:          inst.LatestLicense.Edition,
			State:            st,
			ExpiresAt:        utcTimePtr(inst.LatestLicense.ExpiresAt),
			MaintenanceUntil: utcTimePtr(inst.LatestLicense.MaintenanceUntil),
			DevicesUsed:      inst.DeviceCount,
			OverCapacity:     inst.DeviceCount > seats,
			WritesBlocked:    st == "revoked" || st == "expired",
		}
	}
	return nil
}
