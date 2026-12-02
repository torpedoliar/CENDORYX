package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/policyrules"
	"github.com/jackc/pgx/v5"
)

const (
	// PublishBlockedCategoryPendingPR2 marks preflight reports for policies carrying
	// universal category items in PR 1: categories can be previewed and saved as drafts,
	// while publish stays blocked on the server until PR 2 lands agent-side apply.
	PublishBlockedCategoryPendingPR2 = "category_apply_pending_pr2"

	// PublishBlockedItemsAllowlistMismatch marks preflight reports for package-only
	// policies where kiosk.items and kiosk.allowlist diverge from the effective phase-1
	// Android allowlist.
	PublishBlockedItemsAllowlistMismatch = "kiosk_items_allowlist_mismatch"

	kioskInventoryFreshnessWindow = 24 * time.Hour
	kioskOnlineWindow             = 5 * time.Minute
	kioskAgentPackage             = "id.cendoryx.agent"
)

// KioskPreflightUnmetItem describes one required category or package missing on a device.
type KioskPreflightUnmetItem struct {
	Type     string `json:"type"`
	Category string `json:"category,omitempty"`
	Package  string `json:"package,omitempty"`
	Reason   string `json:"reason"`
}

// KioskPreflightUnmetDevice describes one target Android device that failed kiosk readiness.
type KioskPreflightUnmetDevice struct {
	DeviceID            string                    `json:"device_id"`
	DeviceName          string                    `json:"device_name"`
	SerialNumber        *string                   `json:"serial_number,omitempty"`
	Manufacturer        *string                   `json:"manufacturer,omitempty"`
	Model               *string                   `json:"model,omitempty"`
	ConnectionState     string                    `json:"connection_state"`
	InventoryReportedAt *string                   `json:"inventory_reported_at,omitempty"`
	Reason              string                    `json:"reason"`
	UnmetItems          []KioskPreflightUnmetItem `json:"unmet_items"`
}

// KioskPreflightReport summarizes target-device readiness for a policy's kiosk rule.
type KioskPreflightReport struct {
	Ready                bool                        `json:"ready"`
	PublishBlockedReason string                      `json:"publish_blocked_reason,omitempty"`
	TargetDeviceCount    int                         `json:"target_device_count"`
	SatisfiedCount       int                         `json:"satisfied_count"`
	OfflineCachedCount   int                         `json:"offline_cached_count"`
	UnmetDevices         []KioskPreflightUnmetDevice `json:"unmet_devices"`
}

// KioskPreflightError is returned by PublishPolicy when kiosk readiness or the PR 1
// category rollout guardrail blocks publishing. The HTTP layer maps it to 422.
type KioskPreflightError struct {
	Report KioskPreflightReport
}

func (e *KioskPreflightError) Error() string {
	return "kiosk preflight failed: " + e.Reason()
}

// Reason returns the human-readable failure reason for HTTP 422 responses.
func (e *KioskPreflightError) Reason() string {
	switch e.Report.PublishBlockedReason {
	case PublishBlockedCategoryPendingPR2:
		return "universal kiosk categories can be previewed and saved as drafts in PR 1, but publishing requires agent apply support in PR 2"
	case PublishBlockedItemsAllowlistMismatch:
		return "package-only kiosk items and allowlist must match before publishing"
	default:
		return "some target devices do not satisfy the kiosk app requirements"
	}
}

type preflightAppRow struct {
	launchable *bool
	categories []string
}

type preflightDeviceState struct {
	id           string
	name         string
	serialNumber *string
	manufacturer *string
	model        *string
	lastSeenAt   *time.Time
	reportedAt   *time.Time
	apps         map[string]preflightAppRow
}

type overrideLookupKey struct {
	manufacturer string
	model        string
	category     string
}

func checkKioskReadinessTx(ctx context.Context, tx pgx.Tx, policyID string, rules []byte, now time.Time) (KioskPreflightReport, error) {
	report := KioskPreflightReport{
		Ready:        true,
		UnmetDevices: []KioskPreflightUnmetDevice{},
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal(rules, &root); err != nil {
		return KioskPreflightReport{}, err
	}
	rawKiosk, ok := root["kiosk"]
	if !ok {
		return report, nil
	}
	var kioskObj map[string]json.RawMessage
	if err := json.Unmarshal(rawKiosk, &kioskObj); err != nil {
		return KioskPreflightReport{}, err
	}
	_, hasItemsField := kioskObj["items"]
	_, hasAllowlistField := kioskObj["allowlist"]

	var kiosk policyrules.KioskConfig
	if err := json.Unmarshal(rawKiosk, &kiosk); err != nil {
		return KioskPreflightReport{}, err
	}

	hasCategoryItems := false
	required := make([]policyrules.KioskItem, 0, len(kiosk.Items)+len(kiosk.Allowlist))
	seenRequiredPkgs := make(map[string]bool, len(kiosk.Items)+len(kiosk.Allowlist))
	itemAllPkgs := make(map[string]bool, len(kiosk.Items))
	itemNonAgentPkgs := make(map[string]bool, len(kiosk.Items))
	for _, item := range kiosk.Items {
		if item.Type == "category" {
			hasCategoryItems = true
			required = append(required, item)
			continue
		}
		if item.Type == "package" {
			itemAllPkgs[item.Package] = true
			if item.Package != kioskAgentPackage {
				itemNonAgentPkgs[item.Package] = true
				if !seenRequiredPkgs[item.Package] {
					seenRequiredPkgs[item.Package] = true
					required = append(required, item)
				}
			}
		}
	}

	allowAllPkgs := make(map[string]bool, len(kiosk.Allowlist))
	allowNonAgentPkgs := make(map[string]bool, len(kiosk.Allowlist))
	for _, pkg := range kiosk.Allowlist {
		allowAllPkgs[pkg] = true
		if pkg != kioskAgentPackage {
			allowNonAgentPkgs[pkg] = true
			if !seenRequiredPkgs[pkg] {
				seenRequiredPkgs[pkg] = true
				required = append(required, policyrules.KioskItem{Type: "package", Package: pkg})
			}
		}
	}

	packageOnlyMismatch := false
	if hasItemsField && !hasCategoryItems {
		if len(itemNonAgentPkgs) != len(allowNonAgentPkgs) {
			packageOnlyMismatch = true
		} else {
			for pkg := range itemNonAgentPkgs {
				if !allowNonAgentPkgs[pkg] {
					packageOnlyMismatch = true
					break
				}
			}
		}
		if !packageOnlyMismatch {
			// Self-pin in items requires id.cendoryx.agent in allowlist, and explicit items: []
			// (clear kiosk) conflicts with a self-pinning allowlist: ["id.cendoryx.agent"].
			if itemAllPkgs[kioskAgentPackage] && !allowAllPkgs[kioskAgentPackage] {
				packageOnlyMismatch = true
			}
			if len(kiosk.Items) == 0 && len(allowAllPkgs) > 0 {
				packageOnlyMismatch = true
			}
			// Explicit non-empty items also requires allowlist field to be present for phase-1 agent apply.
			if len(kiosk.Items) > 0 && !hasAllowlistField {
				packageOnlyMismatch = true
			}
		}
	}

	if len(required) == 0 && !hasCategoryItems && !packageOnlyMismatch {
		return report, nil
	}

	overrides := make(map[overrideLookupKey]string, len(kiosk.ModelOverrides))
	for _, ov := range kiosk.ModelOverrides {
		key := overrideLookupKey{
			manufacturer: strings.ToLower(strings.TrimSpace(ov.Manufacturer)),
			model:        strings.ToLower(strings.TrimSpace(ov.Model)),
			category:     ov.Category,
		}
		overrides[key] = ov.Package
	}

	rows, err := tx.Query(ctx, `
		SELECT d.id::text, COALESCE(NULLIF(d.serial_number, ''), d.id::text) AS device_name,
		       d.serial_number, d.manufacturer, d.model, d.last_seen_at,
		       da.package_name, da.launchable, da.categories, da.reported_at
		  FROM policy p
		  JOIN device d ON d.tenant_id = p.tenant_id AND d.group_id = p.group_id
		  LEFT JOIN device_app da ON da.tenant_id = d.tenant_id AND da.device_id = d.id
		 WHERE p.id = $1
		   AND d.retired_at IS NULL
		   AND d.platform = 'android'
		 ORDER BY d.id, da.package_name`, policyID)
	if err != nil {
		return KioskPreflightReport{}, fmt.Errorf("query kiosk preflight devices: %w", err)
	}
	defer rows.Close()

	deviceOrder := make([]string, 0, 16)
	devices := make(map[string]*preflightDeviceState, 16)
	for rows.Next() {
		var devID, devName string
		var serial, mfr, model *string
		var lastSeenAt *time.Time
		var pkgName *string
		var launchable *bool
		var categories []string
		var reportedAt *time.Time
		if err := rows.Scan(
			&devID, &devName, &serial, &mfr, &model, &lastSeenAt,
			&pkgName, &launchable, &categories, &reportedAt,
		); err != nil {
			return KioskPreflightReport{}, fmt.Errorf("scan kiosk preflight device: %w", err)
		}
		st, exists := devices[devID]
		if !exists {
			st = &preflightDeviceState{
				id:           devID,
				name:         devName,
				serialNumber: serial,
				manufacturer: mfr,
				model:        model,
				lastSeenAt:   lastSeenAt,
				apps:         make(map[string]preflightAppRow, 32),
			}
			devices[devID] = st
			deviceOrder = append(deviceOrder, devID)
		}
		if reportedAt != nil && (st.reportedAt == nil || reportedAt.After(*st.reportedAt)) {
			t := *reportedAt
			st.reportedAt = &t
		}
		if pkgName != nil {
			st.apps[*pkgName] = preflightAppRow{
				launchable: launchable,
				categories: categories,
			}
		}
	}
	if err := rows.Err(); err != nil {
		return KioskPreflightReport{}, fmt.Errorf("iterate kiosk preflight devices: %w", err)
	}

	utcNow := now.UTC()
	report.TargetDeviceCount = len(deviceOrder)
	for _, devID := range deviceOrder {
		dev := devices[devID]
		connState := "offline"
		if dev.lastSeenAt != nil && utcNow.Sub(*dev.lastSeenAt) < kioskOnlineWindow {
			connState = "online"
		}
		var reportedAtStr *string
		if dev.reportedAt != nil {
			s := dev.reportedAt.UTC().Format(time.RFC3339)
			reportedAtStr = &s
		}

		if dev.reportedAt == nil {
			report.UnmetDevices = append(report.UnmetDevices, KioskPreflightUnmetDevice{
				DeviceID:            dev.id,
				DeviceName:          dev.name,
				SerialNumber:        dev.serialNumber,
				Manufacturer:        dev.manufacturer,
				Model:               dev.model,
				ConnectionState:     connState,
				InventoryReportedAt: nil,
				Reason:              "no_inventory",
				UnmetItems:          uniformUnmetItems(required, "no_inventory"),
			})
			continue
		}

		if utcNow.Sub(*dev.reportedAt) >= kioskInventoryFreshnessWindow {
			report.UnmetDevices = append(report.UnmetDevices, KioskPreflightUnmetDevice{
				DeviceID:            dev.id,
				DeviceName:          dev.name,
				SerialNumber:        dev.serialNumber,
				Manufacturer:        dev.manufacturer,
				Model:               dev.model,
				ConnectionState:     connState,
				InventoryReportedAt: reportedAtStr,
				Reason:              "stale_inventory",
				UnmetItems:          uniformUnmetItems(required, "stale_inventory"),
			})
			continue
		}

		unmet := evaluateDeviceItems(dev, required, overrides)
		if len(unmet) > 0 {
			report.UnmetDevices = append(report.UnmetDevices, KioskPreflightUnmetDevice{
				DeviceID:            dev.id,
				DeviceName:          dev.name,
				SerialNumber:        dev.serialNumber,
				Manufacturer:        dev.manufacturer,
				Model:               dev.model,
				ConnectionState:     connState,
				InventoryReportedAt: reportedAtStr,
				Reason:              "unmet_requirements",
				UnmetItems:          unmet,
			})
			continue
		}

		report.SatisfiedCount++
		if connState == "offline" {
			report.OfflineCachedCount++
		}
	}

	report.Ready = len(report.UnmetDevices) == 0
	if hasCategoryItems {
		// PR 1 rollout guardrail: categories can be previewed and saved as drafts, never published.
		report.Ready = false
		report.PublishBlockedReason = PublishBlockedCategoryPendingPR2
	} else if packageOnlyMismatch {
		report.Ready = false
		report.PublishBlockedReason = PublishBlockedItemsAllowlistMismatch
	}
	return report, nil
}

func uniformUnmetItems(required []policyrules.KioskItem, reason string) []KioskPreflightUnmetItem {
	out := make([]KioskPreflightUnmetItem, 0, len(required))
	for _, item := range required {
		out = append(out, KioskPreflightUnmetItem{
			Type:     item.Type,
			Category: item.Category,
			Package:  item.Package,
			Reason:   reason,
		})
	}
	return out
}

func evaluateDeviceItems(dev *preflightDeviceState, required []policyrules.KioskItem, overrides map[overrideLookupKey]string) []KioskPreflightUnmetItem {
	mfr := ""
	if dev.manufacturer != nil {
		mfr = strings.ToLower(strings.TrimSpace(*dev.manufacturer))
	}
	model := ""
	if dev.model != nil {
		model = strings.ToLower(strings.TrimSpace(*dev.model))
	}
	var unmet []KioskPreflightUnmetItem
	for _, item := range required {
		if item.Type == "package" {
			app, installed := dev.apps[item.Package]
			if !installed {
				unmet = append(unmet, KioskPreflightUnmetItem{
					Type:    "package",
					Package: item.Package,
					Reason:  "missing_package",
				})
			} else if app.launchable != nil && !*app.launchable {
				unmet = append(unmet, KioskPreflightUnmetItem{
					Type:    "package",
					Package: item.Package,
					Reason:  "not_launchable",
				})
			}
			continue
		}

		// Category item: model override takes precedence when manufacturer and model match.
		if mfr != "" && model != "" {
			if overridePkg, hasOverride := overrides[overrideLookupKey{manufacturer: mfr, model: model, category: item.Category}]; hasOverride {
				app, installed := dev.apps[overridePkg]
				if !installed {
					unmet = append(unmet, KioskPreflightUnmetItem{
						Type:     "category",
						Category: item.Category,
						Package:  overridePkg,
						Reason:   "missing_package",
					})
				} else if app.launchable != nil && !*app.launchable {
					unmet = append(unmet, KioskPreflightUnmetItem{
						Type:     "category",
						Category: item.Category,
						Package:  overridePkg,
						Reason:   "not_launchable",
					})
				}
				continue
			}
		}

		matched := false
		for _, app := range dev.apps {
			if app.launchable != nil && !*app.launchable {
				continue
			}
			for _, cat := range app.categories {
				if cat == item.Category {
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		if !matched {
			unmet = append(unmet, KioskPreflightUnmetItem{
				Type:     "category",
				Category: item.Category,
				Reason:   "missing_category",
			})
		}
	}
	return unmet
}

// PreflightKiosk evaluates kiosk readiness for a policy without mutating policy state.
// If rules is empty, it reads the policy's current draft (or latest published version).
func (p *PG) PreflightKiosk(ctx context.Context, tenantID, policyID string, rules []byte, now time.Time) (KioskPreflightReport, error) {
	if !ids.IsUUID(policyID) {
		return KioskPreflightReport{}, ErrPolicyNotFound
	}
	if len(rules) > 0 {
		if err := policyrules.Validate(rules); err != nil {
			return KioskPreflightReport{}, &PolicyRulesError{Reason: err.Error()}
		}
	}
	pid := ids.Normalize(policyID)
	var report KioskPreflightReport
	err := p.withTenant(ctx, tenantID, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM policy WHERE id = $1)", pid).Scan(&exists); err != nil {
			return fmt.Errorf("check policy: %w", err)
		}
		if !exists {
			return ErrPolicyNotFound
		}
		effectiveRules := rules
		if len(effectiveRules) == 0 {
			err := tx.QueryRow(ctx, `SELECT rules FROM policy_version
				 WHERE policy_id = $1
				 ORDER BY (state = 'draft') DESC, version_number DESC LIMIT 1`, pid).Scan(&effectiveRules)
			if errors.Is(err, pgxErrNoRows) {
				effectiveRules = []byte("{}")
			} else if err != nil {
				return fmt.Errorf("read policy rules for preflight: %w", err)
			}
		}
		var err error
		report, err = checkKioskReadinessTx(ctx, tx, pid, effectiveRules, now)
		return err
	})
	if err != nil {
		return KioskPreflightReport{}, err
	}
	return report, nil
}
