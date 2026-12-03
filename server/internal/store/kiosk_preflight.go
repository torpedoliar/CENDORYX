package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/policyrules"
	"github.com/jackc/pgx/v5"
)

const (
	// KioskCapabilityCategoriesV1 is the heartbeat capability token proving the Android
	// agent supports Stage 2 deterministic category resolution and minimal companions.
	KioskCapabilityCategoriesV1 = "kiosk_categories_v1"

	// PublishBlockedNoCapableTargetDevices marks preflight reports for category / PR2-only
	// kiosk policies when the target group has zero active Android devices.
	PublishBlockedNoCapableTargetDevices = "no_capable_target_devices"

	// PublishBlockedAgentUpgradeRequired marks preflight reports when one or more target
	// devices have not reported KioskCapabilityCategoriesV1.
	PublishBlockedAgentUpgradeRequired = "agent_upgrade_required"

	// PublishBlockedItemsAllowlistMismatch marks preflight reports for package-only
	// policies where kiosk.items and kiosk.allowlist diverge (or target pre-PR2 devices
	// without a compatible allowlist).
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
	AgentVersion        *string                   `json:"agent_version,omitempty"`
	AgentVersionCode    *int64                    `json:"agent_version_code,omitempty"`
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

// KioskPreflightError is returned by PublishPolicy when kiosk readiness or capability
// guardrails block publishing. The HTTP layer maps it to 422.
type KioskPreflightError struct {
	Report KioskPreflightReport
}

func (e *KioskPreflightError) Error() string {
	return "kiosk preflight failed: " + e.Reason()
}

// Reason returns the human-readable failure reason for HTTP 422 responses.
func (e *KioskPreflightError) Reason() string {
	switch e.Report.PublishBlockedReason {
	case PublishBlockedNoCapableTargetDevices:
		return "no capable target Android devices in this group; cannot verify kiosk category readiness before publishing"
	case PublishBlockedAgentUpgradeRequired:
		return "one or more target devices must upgrade to an agent supporting kiosk_categories_v1 before publishing"
	case PublishBlockedItemsAllowlistMismatch:
		return "package-only kiosk items and allowlist must match before publishing"
	default:
		return "some target devices do not satisfy the kiosk app requirements"
	}
}

type preflightAppRow struct {
	isSystem          bool
	launchable        *bool
	categories        []string
	defaultCategories []string
}

type preflightDeviceState struct {
	id                string
	name              string
	serialNumber      *string
	manufacturer      *string
	model             *string
	agentVersion      *string
	agentVersionCode  *int64
	agentCapabilities []string
	lastSeenAt        *time.Time
	reportedAt        *time.Time
	apps              map[string]preflightAppRow
}

type overrideLookupKey struct {
	manufacturer string
	model        string
	category     string
}

func hasCapability(caps []string, target string) bool {
	for _, c := range caps {
		if c == target {
			return true
		}
	}
	return false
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

	var appsCfg struct {
		Blocked []string `json:"blocked"`
	}
	if rawApps, ok := root["apps"]; ok {
		_ = json.Unmarshal(rawApps, &appsCfg)
	}
	blockedSet := make(map[string]bool, len(appsCfg.Blocked))
	for _, pkg := range appsCfg.Blocked {
		blockedSet[pkg] = true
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

	// {"kiosk":{"items":[]}} without "allowlist" requires PR2 (kiosk_categories_v1) because pre-PR1
	// agents reject kiosk rules lacking an "allowlist" field; explicit allowlist: [] remains safe for all agents.
	clearWithoutAllowlist := hasItemsField && !hasCategoryItems && len(kiosk.Items) == 0 && !hasAllowlistField
	itemsOnlyWithoutAllowlist := hasItemsField && !hasCategoryItems && len(kiosk.Items) > 0 && !hasAllowlistField
	requiresPR2 := hasCategoryItems || itemsOnlyWithoutAllowlist || clearWithoutAllowlist

	packageOnlyMismatch := false
	if hasItemsField && !hasCategoryItems && (hasAllowlistField || len(kiosk.Items) > 0) {
		if hasAllowlistField {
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
				// (clear kiosk) conflicts with a non-empty allowlist.
				if itemAllPkgs[kioskAgentPackage] && !allowAllPkgs[kioskAgentPackage] {
					packageOnlyMismatch = true
				}
				if len(kiosk.Items) == 0 && len(allowAllPkgs) > 0 {
					packageOnlyMismatch = true
				}
			}
		}
	}

	if len(required) == 0 && !requiresPR2 && !packageOnlyMismatch {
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
		       d.agent_capabilities, d.agent_version, d.agent_version_code,
		       da.package_name, da.is_system, da.launchable, da.categories, da.default_categories, da.reported_at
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
		var serial, mfr, model, agentVer *string
		var agentVerCode *int64
		var agentCaps []string
		var lastSeenAt *time.Time
		var pkgName *string
		var isSystem *bool
		var launchable *bool
		var categories, defaultCategories []string
		var reportedAt *time.Time
		if err := rows.Scan(
			&devID, &devName, &serial, &mfr, &model, &lastSeenAt,
			&agentCaps, &agentVer, &agentVerCode,
			&pkgName, &isSystem, &launchable, &categories, &defaultCategories, &reportedAt,
		); err != nil {
			return KioskPreflightReport{}, fmt.Errorf("scan kiosk preflight device: %w", err)
		}
		st, exists := devices[devID]
		if !exists {
			st = &preflightDeviceState{
				id:                devID,
				name:              devName,
				serialNumber:      serial,
				manufacturer:      mfr,
				model:             model,
				agentVersion:      agentVer,
				agentVersionCode:  agentVerCode,
				agentCapabilities: agentCaps,
				lastSeenAt:        lastSeenAt,
				apps:              make(map[string]preflightAppRow, 32),
			}
			devices[devID] = st
			deviceOrder = append(deviceOrder, devID)
		}
		if reportedAt != nil && (st.reportedAt == nil || reportedAt.After(*st.reportedAt)) {
			t := *reportedAt
			st.reportedAt = &t
		}
		if pkgName != nil {
			sys := isSystem != nil && *isSystem
			st.apps[*pkgName] = preflightAppRow{
				isSystem:          sys,
				launchable:        launchable,
				categories:        categories,
				defaultCategories: defaultCategories,
			}
		}
	}
	if err := rows.Err(); err != nil {
		return KioskPreflightReport{}, fmt.Errorf("iterate kiosk preflight devices: %w", err)
	}

	utcNow := now.UTC()
	report.TargetDeviceCount = len(deviceOrder)
	if requiresPR2 && report.TargetDeviceCount == 0 {
		report.Ready = false
		report.PublishBlockedReason = PublishBlockedNoCapableTargetDevices
		return report, nil
	}

	anyMissingCatCap := false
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

		if requiresPR2 && !hasCapability(dev.agentCapabilities, KioskCapabilityCategoriesV1) {
			anyMissingCatCap = true
			report.UnmetDevices = append(report.UnmetDevices, KioskPreflightUnmetDevice{
				DeviceID:            dev.id,
				DeviceName:          dev.name,
				SerialNumber:        dev.serialNumber,
				Manufacturer:        dev.manufacturer,
				Model:               dev.model,
				AgentVersion:        dev.agentVersion,
				AgentVersionCode:    dev.agentVersionCode,
				ConnectionState:     connState,
				InventoryReportedAt: reportedAtStr,
				Reason:              "agent_unsupported",
				UnmetItems:          uniformUnmetItems(required, "agent_unsupported"),
			})
			continue
		}

		if len(required) == 0 {
			report.SatisfiedCount++
			if connState == "offline" {
				report.OfflineCachedCount++
			}
			continue
		}

		if dev.reportedAt == nil {
			report.UnmetDevices = append(report.UnmetDevices, KioskPreflightUnmetDevice{
				DeviceID:            dev.id,
				DeviceName:          dev.name,
				SerialNumber:        dev.serialNumber,
				Manufacturer:        dev.manufacturer,
				Model:               dev.model,
				AgentVersion:        dev.agentVersion,
				AgentVersionCode:    dev.agentVersionCode,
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
				AgentVersion:        dev.agentVersion,
				AgentVersionCode:    dev.agentVersionCode,
				ConnectionState:     connState,
				InventoryReportedAt: reportedAtStr,
				Reason:              "stale_inventory",
				UnmetItems:          uniformUnmetItems(required, "stale_inventory"),
			})
			continue
		}

		unmet := evaluateDeviceItems(dev, required, overrides, blockedSet, requiresPR2)
		if len(unmet) > 0 {
			report.UnmetDevices = append(report.UnmetDevices, KioskPreflightUnmetDevice{
				DeviceID:            dev.id,
				DeviceName:          dev.name,
				SerialNumber:        dev.serialNumber,
				Manufacturer:        dev.manufacturer,
				Model:               dev.model,
				AgentVersion:        dev.agentVersion,
				AgentVersionCode:    dev.agentVersionCode,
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

	if packageOnlyMismatch || (itemsOnlyWithoutAllowlist && anyMissingCatCap) {
		// Preserve allowlist mismatch guardrail when package-only items lack a compatible allowlist
		// on pre-PR2 devices or diverge from allowlist.
		report.Ready = false
		report.PublishBlockedReason = PublishBlockedItemsAllowlistMismatch
	} else if requiresPR2 && anyMissingCatCap {
		report.Ready = false
		report.PublishBlockedReason = PublishBlockedAgentUpgradeRequired
	} else {
		report.Ready = len(report.UnmetDevices) == 0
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

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func launchableSatisfied(launchable *bool, requireExplicitTrue bool) bool {
	if launchable == nil {
		return !requireExplicitTrue
	}
	return *launchable
}

func resolveDeviceCategoryPackage(
	dev *preflightDeviceState,
	category string,
	overrides map[overrideLookupKey]string,
	blockedSet map[string]bool,
) (pkg string, unmetReason string, unmetPkg string) {
	mfr := ""
	if dev.manufacturer != nil {
		mfr = strings.ToLower(strings.TrimSpace(*dev.manufacturer))
	}
	model := ""
	if dev.model != nil {
		model = strings.ToLower(strings.TrimSpace(*dev.model))
	}
	if mfr != "" && model != "" {
		if overridePkg, hasOverride := overrides[overrideLookupKey{manufacturer: mfr, model: model, category: category}]; hasOverride {
			if blockedSet[overridePkg] {
				return "", "blocked_by_apps_rule", overridePkg
			}
			app, installed := dev.apps[overridePkg]
			if !installed {
				return "", "missing_package", overridePkg
			}
			if !launchableSatisfied(app.launchable, true) {
				return "", "not_launchable", overridePkg
			}
			return overridePkg, "", ""
		}
	}

	type catCandidate struct {
		pkg      string
		isSystem bool
	}
	var defaultCandidates []string
	var categoryCandidates []catCandidate
	hadBlockedCandidate := false

	for pkgName, app := range dev.apps {
		if pkgName == "android" || pkgName == kioskAgentPackage {
			continue
		}
		if app.launchable == nil || !*app.launchable {
			continue
		}
		inDefault := containsString(app.defaultCategories, category)
		inCat := containsString(app.categories, category)
		if !inDefault && !inCat {
			continue
		}
		if blockedSet[pkgName] {
			hadBlockedCandidate = true
			continue
		}
		if inDefault {
			defaultCandidates = append(defaultCandidates, pkgName)
		}
		if inCat {
			categoryCandidates = append(categoryCandidates, catCandidate{pkg: pkgName, isSystem: app.isSystem})
		}
	}

	if len(defaultCandidates) > 0 {
		sort.Strings(defaultCandidates)
		return defaultCandidates[0], "", ""
	}
	if len(categoryCandidates) > 0 {
		sort.Slice(categoryCandidates, func(i, j int) bool {
			if categoryCandidates[i].isSystem != categoryCandidates[j].isSystem {
				return categoryCandidates[i].isSystem
			}
			return categoryCandidates[i].pkg < categoryCandidates[j].pkg
		})
		return categoryCandidates[0].pkg, "", ""
	}
	if hadBlockedCandidate {
		return "", "blocked_by_apps_rule", ""
	}
	return "", "missing_category", ""
}

func evaluateDeviceItems(
	dev *preflightDeviceState,
	required []policyrules.KioskItem,
	overrides map[overrideLookupKey]string,
	blockedSet map[string]bool,
	requiresPR2 bool,
) []KioskPreflightUnmetItem {
	var unmet []KioskPreflightUnmetItem
	for _, item := range required {
		if item.Type == "package" {
			if blockedSet[item.Package] {
				unmet = append(unmet, KioskPreflightUnmetItem{
					Type:    "package",
					Package: item.Package,
					Reason:  "blocked_by_apps_rule",
				})
				continue
			}
			app, installed := dev.apps[item.Package]
			if !installed {
				unmet = append(unmet, KioskPreflightUnmetItem{
					Type:    "package",
					Package: item.Package,
					Reason:  "missing_package",
				})
			} else if !launchableSatisfied(app.launchable, requiresPR2) {
				unmet = append(unmet, KioskPreflightUnmetItem{
					Type:    "package",
					Package: item.Package,
					Reason:  "not_launchable",
				})
			}
			continue
		}

		_, reason, pkg := resolveDeviceCategoryPackage(dev, item.Category, overrides, blockedSet)
		if reason != "" {
			unmet = append(unmet, KioskPreflightUnmetItem{
				Type:     "category",
				Category: item.Category,
				Package:  pkg,
				Reason:   reason,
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
