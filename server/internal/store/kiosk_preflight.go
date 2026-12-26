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

	// KioskCapabilityPrereqInstallV1 is the heartbeat capability token proving the Android
	// agent supports Stage 3 verified pre-kiosk prerequisite APK installation.
	KioskCapabilityPrereqInstallV1 = "kiosk_prereq_install_v1"

	// KioskCapabilitySingleV1 is the heartbeat capability token proving the Android agent
	// holds a one-app kiosk itself. Agents without it (0.4.0 and older) only fill the
	// allowlist for a non-agent app and wait for that app to pin itself, which never
	// happens: they accept the policy and report it applied while nothing is held.
	KioskCapabilitySingleV1 = "kiosk_single_v1"

	// PublishBlockedNoCapableTargetDevices marks preflight reports for category / PR2-only
	// kiosk policies when the target group has zero active Android devices.
	PublishBlockedNoCapableTargetDevices = "no_capable_target_devices"

	// PublishBlockedAgentUpgradeRequired marks preflight reports when one or more target
	// devices have not reported the capability the kiosk shape needs: KioskCapabilityCategoriesV1,
	// KioskCapabilityPrereqInstallV1, or KioskCapabilitySingleV1.
	PublishBlockedAgentUpgradeRequired = "agent_upgrade_required"

	// PublishBlockedItemsAllowlistMismatch marks preflight reports for package-only
	// policies where kiosk.items and kiosk.allowlist diverge (or target pre-PR2 devices
	// without a compatible allowlist).
	PublishBlockedItemsAllowlistMismatch = "kiosk_items_allowlist_mismatch"

	kioskInventoryFreshnessWindow = 24 * time.Hour
	kioskAgentPackage             = "id.cendoryx.agent"
	kioskPrereqMinFreeBytes       = int64(100 << 20)
	kioskPrereqStorageHeadroom    = int64(50 << 20)
)

// KioskPreflightUnmetItem describes one required category or package missing on a device.
type KioskPreflightUnmetItem struct {
	Type      string `json:"type"`
	Category  string `json:"category,omitempty"`
	Package   string `json:"package,omitempty"`
	ReleaseID string `json:"release_id,omitempty"`
	Reason    string `json:"reason"`
}

// KioskPlannedInstall describes one verified tenant APK release that will be auto-installed
// on a device before activating the published kiosk policy.
type KioskPlannedInstall struct {
	DeviceID    string `json:"device_id"`
	DeviceName  string `json:"device_name"`
	Package     string `json:"package"`
	ReleaseID   string `json:"release_id"`
	VersionName string `json:"version_name"`
	VersionCode int64  `json:"version_code"`
	SHA256      string `json:"sha256"`
	SizeBytes   int64  `json:"size_bytes"`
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
	PendingInstallCount  int                         `json:"pending_install_count"`
	PlannedInstalls      []KioskPlannedInstall       `json:"planned_installs"`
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
		return "one or more target devices must upgrade to an agent supporting the required kiosk capabilities before publishing"
	case PublishBlockedItemsAllowlistMismatch:
		return "package-only kiosk items and allowlist must match before publishing"
	case "release_not_approved":
		return "one or more kiosk prerequisite releases are no longer approved for kiosk"
	case "release_not_launchable":
		return "one or more kiosk prerequisite releases have no launcher activity"
	default:
		return "some target devices do not satisfy the kiosk app requirements"
	}
}

type preflightAppRow struct {
	versionCode       int64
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
	sdkInt            *int
	supportedABIs     []string
	storageFreeBytes  *int64
	agentVersion      *string
	agentVersionCode  *int64
	agentCapabilities []string
	lastSeenAt        *time.Time
	reportedAt        *time.Time
	apps              map[string]preflightAppRow
}

type prereqLookupKey struct {
	forType string
	target  string
}

func loadKioskPrerequisiteReleasesTx(ctx context.Context, tx pgx.Tx, prereqs []policyrules.KioskPrerequisite) (map[string]APKRelease, error) {
	out := make(map[string]APKRelease, len(prereqs))
	if len(prereqs) == 0 {
		return out, nil
	}
	seen := make(map[string]bool, len(prereqs))
	releaseIDs := make([]string, 0, len(prereqs))
	for _, pr := range prereqs {
		norm := ids.Normalize(pr.ReleaseID)
		if !seen[norm] {
			seen[norm] = true
			releaseIDs = append(releaseIDs, norm)
		}
	}
	rows, err := tx.Query(ctx, `SELECT `+apkReleaseColumns+` FROM apk_release WHERE id = ANY($1::uuid[])`, releaseIDs)
	if err != nil {
		return nil, fmt.Errorf("query kiosk prerequisite releases: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		rel, err := scanAPKRelease(rows)
		if err != nil {
			return nil, fmt.Errorf("scan kiosk prerequisite release: %w", err)
		}
		out[ids.Normalize(rel.ID)] = rel
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate kiosk prerequisite releases: %w", err)
	}
	return out, nil
}

func validateKioskPrerequisitesTx(
	ctx context.Context,
	tx pgx.Tx,
	rules []byte,
	requireApproved bool,
) (map[string]APKRelease, error) {
	var root struct {
		Kiosk policyrules.KioskConfig `json:"kiosk"`
		Apps  struct {
			Blocked []string `json:"blocked"`
		} `json:"apps"`
	}
	if err := json.Unmarshal(rules, &root); err != nil {
		return nil, err
	}
	if len(root.Kiosk.Prerequisites) == 0 {
		return nil, nil
	}
	blockedSet := make(map[string]bool, len(root.Apps.Blocked))
	for _, pkg := range root.Apps.Blocked {
		blockedSet[pkg] = true
	}
	releases, err := loadKioskPrerequisiteReleasesTx(ctx, tx, root.Kiosk.Prerequisites)
	if err != nil {
		return nil, err
	}
	for _, pr := range root.Kiosk.Prerequisites {
		rid := ids.Normalize(pr.ReleaseID)
		rel, ok := releases[rid]
		if !ok {
			return nil, &PolicyRulesError{Reason: fmt.Sprintf("kiosk prerequisite release %s not found in tenant catalog", pr.ReleaseID)}
		}
		if policyrules.IsProtectedPackage(rel.Package) {
			return nil, &PolicyRulesError{Reason: fmt.Sprintf("kiosk prerequisite release package %q is protected", rel.Package)}
		}
		if blockedSet[rel.Package] {
			return nil, &PolicyRulesError{Reason: fmt.Sprintf("kiosk prerequisite release package %q cannot be in apps.blocked", rel.Package)}
		}
		if pr.ForType == "package" && rel.Package != pr.Package {
			return nil, &PolicyRulesError{Reason: fmt.Sprintf("kiosk prerequisite release %s is for package %q, expected %q", pr.ReleaseID, rel.Package, pr.Package)}
		}
		if requireApproved {
			if !rel.ApprovedForKiosk {
				return nil, &PolicyRulesError{Reason: fmt.Sprintf("kiosk prerequisite release %s is not approved for kiosk", pr.ReleaseID)}
			}
			if rel.HasLauncherActivity == nil || !*rel.HasLauncherActivity {
				return nil, &PolicyRulesError{Reason: fmt.Sprintf("kiosk prerequisite release %s has no launcher activity", pr.ReleaseID)}
			}
		}
	}
	return releases, nil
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

// kioskNeedsSingleAppCapability reports whether the published kiosk pins exactly one app
// that is not the agent itself, the shape only a kiosk_single_v1 agent holds. The shape rule
// lives in policyrules so the read path uses the same definition (see effectivePolicyApply).
func kioskNeedsSingleAppCapability(rawKiosk []byte) bool {
	return policyrules.NeedsSingleAppKiosk(json.RawMessage(`{"kiosk":` + string(rawKiosk) + `}`))
}

// kioskAlreadyPublishedTx reports whether the group's latest published version holds the
// same kiosk content as rawKiosk. Publishing it again changes nothing on the devices, so it
// must not be refused over the kiosk_single_v1 capability: the hold is already live.
func kioskAlreadyPublishedTx(ctx context.Context, tx pgx.Tx, policyID string, rawKiosk []byte) (bool, error) {
	var published []byte
	err := tx.QueryRow(ctx, `SELECT v.rules FROM policy p
		  JOIN policy_version v ON v.tenant_id = p.tenant_id AND v.policy_id = p.id
		 WHERE p.id = $1 AND v.state = 'published'
		 ORDER BY v.version_number DESC LIMIT 1`, policyID).Scan(&published)
	if errors.Is(err, pgxErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read published kiosk: %w", err)
	}
	var prev map[string]json.RawMessage
	if err := json.Unmarshal(published, &prev); err != nil {
		return false, fmt.Errorf("read published kiosk: %w", err)
	}
	return sameKioskContent(rawKiosk, prev["kiosk"]), nil
}

// sameKioskContent compares the kiosk fields the agents act on, ignoring styling such as
// layout: a re-styled kiosk holds the same app and needs no new capability.
func sameKioskContent(a, b json.RawMessage) bool {
	type content struct {
		Allowlist      []string                         `json:"allowlist"`
		Items          []policyrules.KioskItem          `json:"items"`
		ModelOverrides []policyrules.KioskModelOverride `json:"model_overrides"`
		Prerequisites  []policyrules.KioskPrerequisite  `json:"prerequisites"`
	}
	var ca, cb content
	if json.Unmarshal(a, &ca) != nil || json.Unmarshal(b, &cb) != nil {
		return false
	}
	ja, _ := json.Marshal(ca)
	jb, _ := json.Marshal(cb)
	return string(ja) == string(jb)
}

func checkKioskReadinessTx(ctx context.Context, tx pgx.Tx, policyID string, rules []byte, now time.Time) (KioskPreflightReport, error) {
	report := KioskPreflightReport{
		Ready:           true,
		PlannedInstalls: []KioskPlannedInstall{},
		UnmetDevices:    []KioskPreflightUnmetDevice{},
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

	prereqReleases, err := validateKioskPrerequisitesTx(ctx, tx, rules, false)
	if err != nil {
		return KioskPreflightReport{}, err
	}
	prereqMap := make(map[prereqLookupKey]APKRelease, len(kiosk.Prerequisites))
	var unapprovedReleaseReason string
	for _, pr := range kiosk.Prerequisites {
		rel := prereqReleases[ids.Normalize(pr.ReleaseID)]
		target := pr.Package
		if pr.ForType == "category" {
			target = pr.Category
		}
		prereqMap[prereqLookupKey{forType: pr.ForType, target: target}] = rel
		if unapprovedReleaseReason == "" {
			if !rel.ApprovedForKiosk {
				unapprovedReleaseReason = "release_not_approved"
			} else if rel.HasLauncherActivity == nil || !*rel.HasLauncherActivity {
				unapprovedReleaseReason = "release_not_launchable"
			}
		}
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
	hasPrerequisites := len(kiosk.Prerequisites) > 0
	requiresPR2 := hasCategoryItems || itemsOnlyWithoutAllowlist || clearWithoutAllowlist || hasPrerequisites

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
		       d.serial_number, d.manufacturer, d.model, d.sdk_int, d.supported_abis, d.storage_free_bytes, d.last_seen_at,
		       d.agent_capabilities, d.agent_version, d.agent_version_code,
		       da.package_name, COALESCE(da.version_code, 0), da.is_system, da.launchable, da.categories, da.default_categories, da.reported_at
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
		var sdkInt *int
		var storageFree *int64
		var devABIs []string
		var agentVerCode *int64
		var agentCaps []string
		var lastSeenAt *time.Time
		var pkgName *string
		var appVerCode int64
		var isSystem *bool
		var launchable *bool
		var categories, defaultCategories []string
		var reportedAt *time.Time
		if err := rows.Scan(
			&devID, &devName, &serial, &mfr, &model, &sdkInt, &devABIs, &storageFree, &lastSeenAt,
			&agentCaps, &agentVer, &agentVerCode,
			&pkgName, &appVerCode, &isSystem, &launchable, &categories, &defaultCategories, &reportedAt,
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
				sdkInt:            sdkInt,
				supportedABIs:     devABIs,
				storageFreeBytes:  storageFree,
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
				versionCode:       appVerCode,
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

	needsSingleCap := kioskNeedsSingleAppCapability(rawKiosk)
	// When the same kiosk is already live in this group, republishing it changes nothing on
	// the devices, so a missing capability must not block: the devices that lack it are still
	// listed in UnmetDevices (as a warning the dashboard shows) but do not set the blocking
	// reason and count as satisfied, so ready stays true and the publish goes through.
	singleCapWarningOnly := false
	if needsSingleCap {
		alreadyPublished, err := kioskAlreadyPublishedTx(ctx, tx, policyID, rawKiosk)
		if err != nil {
			return KioskPreflightReport{}, err
		}
		singleCapWarningOnly = alreadyPublished
	}
	anyMissingCatCap := false
	warningOnlyCount := 0
	for _, devID := range deviceOrder {
		dev := devices[devID]
		connState := "offline"
		if dev.lastSeenAt != nil && utcNow.Sub(*dev.lastSeenAt) < onlineWindow {
			connState = "online"
		}
		var reportedAtStr *string
		if dev.reportedAt != nil {
			s := dev.reportedAt.UTC().Format(time.RFC3339)
			reportedAtStr = &s
		}

		missingBlockingCap := (requiresPR2 && !hasCapability(dev.agentCapabilities, KioskCapabilityCategoriesV1)) ||
			(hasPrerequisites && !hasCapability(dev.agentCapabilities, KioskCapabilityPrereqInstallV1))
		missingSingleCap := needsSingleCap && !hasCapability(dev.agentCapabilities, KioskCapabilitySingleV1)
		if missingBlockingCap || missingSingleCap {
			// A missing single-app capability only blocks a changed kiosk. On a republish of
			// content already live it is a warning: listed, but counted as satisfied so the
			// devices that lack it do not hold the publish back.
			if !(missingSingleCap && !missingBlockingCap && singleCapWarningOnly) {
				anyMissingCatCap = true
			} else {
				warningOnlyCount++
				report.SatisfiedCount++
				if connState == "offline" {
					report.OfflineCachedCount++
				}
			}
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

		unmet, planned := evaluateDeviceItems(dev, required, overrides, blockedSet, prereqMap, requiresPR2)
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

		if len(planned) > 0 {
			report.PendingInstallCount++
			report.PlannedInstalls = append(report.PlannedInstalls, planned...)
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
	} else if anyMissingCatCap {
		// Only PR2 shapes and the single-app gate set this; both need a newer agent.
		report.Ready = false
		report.PublishBlockedReason = PublishBlockedAgentUpgradeRequired
	} else if unapprovedReleaseReason != "" {
		report.Ready = false
		report.PublishBlockedReason = unapprovedReleaseReason
	} else {
		// Warning-only unmet devices (a republish over devices that lack kiosk_single_v1)
		// are listed but do not block, so they do not count against ready.
		report.Ready = len(report.UnmetDevices)-warningOnlyCount == 0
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

func abisIntersect(releaseABIs, deviceABIs []string) bool {
	if len(releaseABIs) == 0 {
		return true
	}
	if len(deviceABIs) == 0 {
		return false
	}
	devSet := make(map[string]bool, len(deviceABIs))
	for _, abi := range deviceABIs {
		devSet[abi] = true
	}
	for _, abi := range releaseABIs {
		if devSet[abi] {
			return true
		}
	}
	return false
}

func checkPrerequisiteCompatibility(dev *preflightDeviceState, rel APKRelease, blockedSet map[string]bool) string {
	if !rel.ApprovedForKiosk {
		return "release_not_approved"
	}
	if rel.HasLauncherActivity == nil || !*rel.HasLauncherActivity {
		return "release_not_launchable"
	}
	if policyrules.IsProtectedPackage(rel.Package) || blockedSet[rel.Package] {
		return "blocked_by_apps_rule"
	}
	if !hasCapability(dev.agentCapabilities, KioskCapabilityPrereqInstallV1) {
		return "agent_unsupported"
	}
	if rel.MinSDK != nil {
		if dev.sdkInt == nil {
			return "unknown_device_sdk"
		}
		if *dev.sdkInt < *rel.MinSDK {
			return "incompatible_sdk"
		}
	}
	if len(rel.SupportedABIs) > 0 && !abisIntersect(rel.SupportedABIs, dev.supportedABIs) {
		return "incompatible_abi"
	}
	neededBytes := 2*rel.SizeBytes + kioskPrereqStorageHeadroom
	if neededBytes < kioskPrereqMinFreeBytes {
		neededBytes = kioskPrereqMinFreeBytes
	}
	if dev.storageFreeBytes == nil || *dev.storageFreeBytes < neededBytes {
		return "insufficient_storage"
	}
	if installedApp, installed := dev.apps[rel.Package]; installed {
		if installedApp.versionCode > rel.VersionCode && !launchableSatisfied(installedApp.launchable, true) {
			return "incompatible_version_downgrade"
		}
	}
	return ""
}

func evaluateDeviceItems(
	dev *preflightDeviceState,
	required []policyrules.KioskItem,
	overrides map[overrideLookupKey]string,
	blockedSet map[string]bool,
	prereqMap map[prereqLookupKey]APKRelease,
	requiresPR2 bool,
) ([]KioskPreflightUnmetItem, []KioskPlannedInstall) {
	var unmet []KioskPreflightUnmetItem
	var planned []KioskPlannedInstall
	plannedSeen := make(map[string]bool)
	addPlanned := func(rel APKRelease) {
		if plannedSeen[rel.ID] {
			return
		}
		plannedSeen[rel.ID] = true
		planned = append(planned, KioskPlannedInstall{
			DeviceID:    dev.id,
			DeviceName:  dev.name,
			Package:     rel.Package,
			ReleaseID:   rel.ID,
			VersionName: rel.VersionName,
			VersionCode: rel.VersionCode,
			SHA256:      rel.SHA256,
			SizeBytes:   rel.SizeBytes,
		})
	}
	devMfr := ""
	if dev.manufacturer != nil {
		devMfr = strings.ToLower(strings.TrimSpace(*dev.manufacturer))
	}
	devModel := ""
	if dev.model != nil {
		devModel = strings.ToLower(strings.TrimSpace(*dev.model))
	}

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
			if installed && launchableSatisfied(app.launchable, requiresPR2) {
				continue
			}
			if rel, hasPrereq := prereqMap[prereqLookupKey{forType: "package", target: item.Package}]; hasPrereq {
				if reason := checkPrerequisiteCompatibility(dev, rel, blockedSet); reason != "" {
					unmet = append(unmet, KioskPreflightUnmetItem{
						Type:      "package",
						Package:   item.Package,
						ReleaseID: rel.ID,
						Reason:    reason,
					})
				} else {
					addPlanned(rel)
				}
				continue
			}
			if !installed {
				unmet = append(unmet, KioskPreflightUnmetItem{
					Type:    "package",
					Package: item.Package,
					Reason:  "missing_package",
				})
			} else {
				unmet = append(unmet, KioskPreflightUnmetItem{
					Type:    "package",
					Package: item.Package,
					Reason:  "not_launchable",
				})
			}
			continue
		}

		_, reason, pkg := resolveDeviceCategoryPackage(dev, item.Category, overrides, blockedSet)
		if reason == "" {
			continue
		}
		if rel, hasPrereq := prereqMap[prereqLookupKey{forType: "category", target: item.Category}]; hasPrereq {
			var overridePkg string
			var hasOverride bool
			if devMfr != "" && devModel != "" {
				overridePkg, hasOverride = overrides[overrideLookupKey{manufacturer: devMfr, model: devModel, category: item.Category}]
			}
			// If this model pins a specific override package, a category prerequisite only covers
			// that model if the release provides the exact override package.
			if hasOverride && overridePkg != rel.Package {
				unmet = append(unmet, KioskPreflightUnmetItem{
					Type:     "category",
					Category: item.Category,
					Package:  pkg,
					Reason:   reason,
				})
				continue
			}
			if installedApp, installed := dev.apps[rel.Package]; installed && launchableSatisfied(installedApp.launchable, true) && installedApp.versionCode >= rel.VersionCode {
				// Release package is already installed at >= release version and launchable, yet
				// category resolution still failed (e.g., blocked by apps.blocked or lacks category intent).
				unmet = append(unmet, KioskPreflightUnmetItem{
					Type:      "category",
					Category:  item.Category,
					Package:   rel.Package,
					ReleaseID: rel.ID,
					Reason:    reason,
				})
				continue
			}
			if compatReason := checkPrerequisiteCompatibility(dev, rel, blockedSet); compatReason != "" {
				unmet = append(unmet, KioskPreflightUnmetItem{
					Type:      "category",
					Category:  item.Category,
					Package:   rel.Package,
					ReleaseID: rel.ID,
					Reason:    compatReason,
				})
			} else {
				addPlanned(rel)
			}
			continue
		}
		unmet = append(unmet, KioskPreflightUnmetItem{
			Type:     "category",
			Category: item.Category,
			Package:  pkg,
			Reason:   reason,
		})
	}
	return unmet, planned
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
