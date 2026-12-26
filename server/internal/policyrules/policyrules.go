// Package policyrules is the single source of truth for the rule shapes a policy version
// may carry (ADR 0041). Every rule here maps to a Device Owner API the Android agent
// really calls; a rule without a concrete enforcement path must not enter the schema, so
// the dashboard never offers a switch that silently does nothing.
//
// Supported rules:
//
//	"kiosk":           {"allowlist": ["com.example.app"], "exit_pin": {salt, hash, iterations}}
//	                   lock task packages; [] clears kiosk; exit_pin is the optional admin
//	                   PIN verifier for leaving the kiosk on the device (ADR 0055)
//	"location":        {"mode": "on"}                        opt-in collection (ADR consent, T10)
//	"camera":          {"disabled": true}
//	"password":        {"quality": "numeric", "min_length": 8}
//	"install":         {"unknown_sources_blocked": true}
//	"usb":             {"blocked": true}    file transfer + physical media mounting (ADR 0048)
//	"bluetooth":       {"blocked": true}    bluetooth + its configuration/sharing (ADR 0048)
//	"status_bar":      {"disabled": true}   DPM.setStatusBarDisabled (ADR 0048)
//	"developer_options": {"blocked": true}  debugging features + safe boot (ADR 0048)
//	"screen_capture":  {"blocked": true}    DPM.setScreenCaptureDisabled, API 21+ (ADR 0048)
//	"factory_reset":   {"blocked": true}    DISALLOW_FACTORY_RESET; strength varies by OEM (ADR 0048)
//	"auto_time":       {"required": true}   DPM.setAutoTimeRequired (ADR 0048)
//	"apps":            {"blocked": ["com.example.game"]}  DPM.setPackagesSuspended (app blocklist)
//
// Unknown rules are rejected with a message naming them. The agent separately treats a
// rule it cannot interpret as unsupported (agent-v1 §11), which is the forward-compat
// half; this validator is the authoring-time half.
package policyrules

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/cendoryx/cendoryx/server/internal/managedconfig"
)

// Bounds keep a rule set small enough that the agent can echo every apply result back in
// one heartbeat, and free of accidental resource use.
const (
	MaxKioskPackages       = 50
	MaxKioskModelOverrides = 100
	MaxKioskPrerequisites  = 20
	MaxManufacturerLength  = 64
	MaxPackageLength       = 200
	MinPasswordLength      = 1
	MaxPasswordLength      = 64
	MaxPasswordQuality     = "complex"
)

// KioskCategories is the closed set of universal kiosk categories supported by PR 1.
var KioskCategories = []string{
	"camera",
	"gallery",
	"notes",
	"calculator",
	"clock",
	"browser",
	"files",
}

var kioskCategorySet = map[string]bool{
	"camera":     true,
	"gallery":    true,
	"notes":      true,
	"calculator": true,
	"clock":      true,
	"browser":    true,
	"files":      true,
}

// IsValidKioskCategory reports whether c is one of the 7 universal kiosk categories.
func IsValidKioskCategory(c string) bool { return kioskCategorySet[c] }

// KioskItem is one entry in kiosk.items: either a universal category or a manual package ID.
type KioskItem struct {
	Type     string `json:"type"`
	Package  string `json:"package,omitempty"`
	Category string `json:"category,omitempty"`
}

// KioskModelOverride pins a universal category to a specific package on one (manufacturer, model).
type KioskModelOverride struct {
	Manufacturer string `json:"manufacturer"`
	Model        string `json:"model"`
	Category     string `json:"category"`
	Package      string `json:"package"`
}

// KioskPrerequisite binds a missing package or category item to an admin-approved tenant APK release.
type KioskPrerequisite struct {
	ForType   string `json:"for_type"`
	Package   string `json:"package,omitempty"`
	Category  string `json:"category,omitempty"`
	ReleaseID string `json:"release_id"`
}

// KioskConfig holds the validated kiosk fields extracted from a policy's rules object.
type KioskConfig struct {
	Allowlist      []string             `json:"allowlist,omitempty"`
	Items          []KioskItem          `json:"items,omitempty"`
	ModelOverrides []KioskModelOverride `json:"model_overrides,omitempty"`
	Prerequisites  []KioskPrerequisite  `json:"prerequisites,omitempty"`
}

// IsProtectedPackage reports whether pkg is a platform/agent package that can never be
// suspended or targeted as a kiosk prerequisite.
func IsProtectedPackage(pkg string) bool { return protectedPackages[pkg] }

// AgentPackage is the Cendoryx Android agent's package: the only app whose self-pin kiosk
// needs no extra agent capability.
const AgentPackage = "id.cendoryx.agent"

// NeedsSingleAppKiosk reports whether rules pins exactly one app that is not the agent
// itself. Only an agent reporting kiosk_single_v1 holds that shape on its own; one without
// the capability fills the allowlist, waits for the app to pin itself (it never does) and
// reports the rule applied while the device stays unlocked. A category resolves per device
// and the agent alone pins itself, so neither needs the capability. This is the single
// definition used by the publish preflight and by the device read path.
func NeedsSingleAppKiosk(rules []byte) bool {
	var root struct {
		Kiosk json.RawMessage `json:"kiosk"`
	}
	if err := json.Unmarshal(rules, &root); err != nil || len(root.Kiosk) == 0 {
		return false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(root.Kiosk, &obj); err != nil {
		return false
	}
	var items []KioskItem
	_ = json.Unmarshal(obj["items"], &items)
	var allowlist []string
	if raw, ok := obj["allowlist"]; ok {
		_ = json.Unmarshal(raw, &allowlist)
	}
	hasCategory, selfPin := false, false
	apps := make(map[string]bool, len(items)+len(allowlist))
	for _, it := range items {
		switch {
		case it.Type == "category":
			hasCategory = true
		case it.Package == AgentPackage:
			selfPin = true
		case it.Package != "":
			apps[it.Package] = true
		}
	}
	for _, pkg := range allowlist {
		if pkg == AgentPackage {
			selfPin = true
		} else {
			apps[pkg] = true
		}
	}
	return !hasCategory && !selfPin && len(apps) == 1
}

// HasKiosk reports whether rules holds the device to any kiosk app or category.
func HasKiosk(rules []byte) bool {
	var root struct {
		Kiosk struct {
			Allowlist []string    `json:"allowlist"`
			Items     []KioskItem `json:"items"`
		} `json:"kiosk"`
	}
	if err := json.Unmarshal(rules, &root); err != nil {
		return false
	}
	return len(root.Kiosk.Allowlist)+len(root.Kiosk.Items) > 0
}

// HasKioskPrerequisites reports whether rules carries a non-empty kiosk.prerequisites array.
func HasKioskPrerequisites(rules []byte) bool {
	var root struct {
		Kiosk struct {
			Prerequisites []KioskPrerequisite `json:"prerequisites"`
		} `json:"kiosk"`
	}
	if err := json.Unmarshal(rules, &root); err != nil {
		return false
	}
	return len(root.Kiosk.Prerequisites) > 0
}

// passwordQualities maps the schema's quality names to their meaning. The names are the
// dashboard's vocabulary; the Android layer translates them to DevicePolicyManager
// constants one-to-one.
var passwordQualities = map[string]bool{
	"none":         true,
	"something":    true,
	"numeric":      true,
	"alphabetic":   true,
	"alphanumeric": true,
	"complex":      true,
}

// Validate accepts only a JSON object whose keys and values match the supported rule set.
// The returned error names the first offending rule so an editor can fix exactly that.
func Validate(rules []byte) error {
	dec := json.NewDecoder(bytes.NewReader(rules))
	var obj map[string]json.RawMessage
	if err := dec.Decode(&obj); err != nil {
		return fmt.Errorf("rules must be a single JSON object")
	}
	if dec.More() {
		return fmt.Errorf("rules must be a single JSON object")
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		var err error
		switch k {
		case "apps":
			err = validateApps(obj[k])
		case "auto_time":
			err = validateFlag(obj[k], k, "required")
		case "bluetooth":
			err = validateFlag(obj[k], k, "blocked")
		case "camera":
			err = validateCamera(obj[k])
		case "developer_options":
			err = validateFlag(obj[k], k, "blocked")
		case "factory_reset":
			err = validateFlag(obj[k], k, "blocked")
		case "install":
			err = validateInstall(obj[k])
		case "kiosk":
			err = validateKiosk(obj[k])
		case "location":
			err = validateLocation(obj[k])
		case "oem_config":
			err = validateOemConfig(obj[k])
		case "managed_config":
			var rule managedconfig.Rule
			rule, err = managedconfig.ParseRule(obj[k])
			if old, exists := obj["oem_config"]; err == nil && exists {
				var legacy struct {
					Package string `json:"package"`
				}
				if json.Unmarshal(old, &legacy) == nil && legacy.Package == rule.Package {
					return fmt.Errorf("oem_config and managed_config cannot target the same package")
				}
			}
		case "web_filter":
			err = validateWebFilter(obj[k])
		case "password":
			err = validatePassword(obj[k])
		case "screen_capture":
			err = validateFlag(obj[k], k, "blocked")
		case "status_bar":
			err = validateFlag(obj[k], k, "disabled")
		case "usb":
			err = validateFlag(obj[k], k, "blocked")
		default:
			return fmt.Errorf("unknown rule %q (supported: apps, auto_time, bluetooth, camera, developer_options, factory_reset, install, kiosk, location, oem_config, password, screen_capture, status_bar, usb, web_filter)", k)
		}
		if err != nil {
			return err
		}
	}
	var kiosk KioskConfig
	var apps struct{ Blocked []string }
	if raw, ok := obj["kiosk"]; ok {
		_ = json.Unmarshal(raw, &kiosk)
	}
	if raw, ok := obj["apps"]; ok {
		_ = json.Unmarshal(raw, &apps)
	}
	const launcher = "id.cendoryx.agent"
	allowed := make(map[string]bool, len(kiosk.Allowlist))
	for _, pkg := range kiosk.Allowlist {
		allowed[pkg] = true
	}
	kioskReferenced := make(map[string]bool, len(kiosk.Allowlist)+len(kiosk.Items)+len(kiosk.ModelOverrides))
	for _, pkg := range kiosk.Allowlist {
		kioskReferenced[pkg] = true
	}
	for _, item := range kiosk.Items {
		if item.Type == "package" && item.Package != "" {
			kioskReferenced[item.Package] = true
		}
	}
	for _, ov := range kiosk.ModelOverrides {
		if ov.Package != "" {
			kioskReferenced[ov.Package] = true
		}
	}
	for _, pkg := range apps.Blocked {
		if kioskReferenced[pkg] {
			return fmt.Errorf("package %q cannot be both kiosk-allowed and blocked", pkg)
		}
	}
	if len(allowed) > 1 && !allowed[launcher] {
		return fmt.Errorf("multi-app kiosk requires %s", launcher)
	}
	return nil
}

func object(raw json.RawMessage) (map[string]json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("must be a JSON object")
	}
	return obj, nil
}

func checkKeys(obj map[string]json.RawMessage, allowed ...string) error {
	for k := range obj {
		ok := false
		for _, a := range allowed {
			if k == a {
				ok = true
				break
			}
		}
		if !ok {
			return fmt.Errorf("unknown field %q", k)
		}
	}
	return nil
}

// validateFlag covers the single-boolean restriction rules (ADR 0048): every rule maps to
// one concrete Device Owner call in the agent, and the field name is the rule's only knob.
func validateFlag(raw json.RawMessage, rule, field string) error {
	obj, err := object(raw)
	if err != nil {
		return fmt.Errorf("%s %w", rule, err)
	}
	if err := checkKeys(obj, field); err != nil {
		return fmt.Errorf("%s %w", rule, err)
	}
	var flag bool
	// A literal true/false only: JSON null would silently unmarshal to false and publish a
	// rule the author never chose.
	if raw := string(bytes.TrimSpace(obj[field])); raw != "true" && raw != "false" {
		return fmt.Errorf("%s %s must be true or false", rule, field)
	}
	if err := json.Unmarshal(obj[field], &flag); err != nil {
		return fmt.Errorf("%s %s must be true or false", rule, field)
	}
	return nil
}

func validateCamera(raw json.RawMessage) error {
	obj, err := object(raw)
	if err != nil {
		return fmt.Errorf("camera %w", err)
	}
	if err := checkKeys(obj, "disabled"); err != nil {
		return fmt.Errorf("camera %w", err)
	}
	var disabled bool
	if err := json.Unmarshal(obj["disabled"], &disabled); err != nil {
		return fmt.Errorf("camera disabled must be true or false")
	}
	return nil
}

func validateInstall(raw json.RawMessage) error {
	obj, err := object(raw)
	if err != nil {
		return fmt.Errorf("install %w", err)
	}
	if err := checkKeys(obj, "unknown_sources_blocked"); err != nil {
		return fmt.Errorf("install %w", err)
	}
	var blocked bool
	if err := json.Unmarshal(obj["unknown_sources_blocked"], &blocked); err != nil {
		return fmt.Errorf("install unknown_sources_blocked must be true or false")
	}
	return nil
}

// validateWebFilter covers the DNS filtering rule (T12): mode off/blocklist/allowlist and
// a bounded list of lower-case domains. Absence or "off" is the default — no filtering.
func validateWebFilter(raw json.RawMessage) error {
	obj, err := object(raw)
	if err != nil {
		return fmt.Errorf("web_filter %w", err)
	}
	if err := checkKeys(obj, "mode", "domains"); err != nil {
		return fmt.Errorf("web_filter %w", err)
	}
	var mode string
	if err := json.Unmarshal(obj["mode"], &mode); err != nil || (mode != "off" && mode != "blocklist" && mode != "allowlist") {
		return fmt.Errorf("web_filter mode must be off, blocklist or allowlist")
	}
	rawDomains, ok := obj["domains"]
	if !ok {
		return fmt.Errorf("web_filter domains is required (an empty array means no list)")
	}
	var domains []string
	if err := json.Unmarshal(rawDomains, &domains); err != nil {
		return fmt.Errorf("web_filter domains must be an array of domain names")
	}
	if len(domains) > 100 {
		return fmt.Errorf("web_filter domains must hold at most 100 entries")
	}
	for _, d := range domains {
		if !validDomain(d) {
			return fmt.Errorf("web_filter domain %q is not a valid domain name", d)
		}
	}
	return nil
}

// validDomain accepts a bare domain or hostname: lower-case labels of letters, digits and
// hyphens, dot-separated, no wildcard, no scheme, no port.
func validDomain(d string) bool {
	if d == "" || len(d) > 253 {
		return false
	}
	labels := strings.Split(d, ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for _, c := range l {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// validateLocation covers the opt-in collection rule (T10): mode "on" collects; the rule
// being absent (or mode "off") is the conservative default — no location, no consent.
func validateLocation(raw json.RawMessage) error {
	obj, err := object(raw)
	if err != nil {
		return fmt.Errorf("location %w", err)
	}
	if err := checkKeys(obj, "mode"); err != nil {
		return fmt.Errorf("location %w", err)
	}
	var mode string
	if err := json.Unmarshal(obj["mode"], &mode); err != nil || (mode != "on" && mode != "off") {
		return fmt.Errorf("location mode must be on or off")
	}
	return nil
}

// MaxBlockedApps bounds the app blocklist so its apply report fits one heartbeat.
const MaxBlockedApps = 100

// protectedPackages can never be blocked: suspending the agent would cut the device off
// from management, and suspending the platform itself would brick the session.
var protectedPackages = map[string]bool{
	"id.cendoryx.agent":    true,
	"android":              true,
	"com.android.systemui": true,
}

// validateApps covers the app blocklist: listed packages are suspended by the Device Owner
// (the app stays installed, its icon greys out and opening it shows the admin notice).
func validateApps(raw json.RawMessage) error {
	obj, err := object(raw)
	if err != nil {
		return fmt.Errorf("apps %w", err)
	}
	if err := checkKeys(obj, "blocked"); err != nil {
		return fmt.Errorf("apps %w", err)
	}
	rawList, ok := obj["blocked"]
	if !ok {
		return fmt.Errorf("apps blocked is required (an empty array unblocks everything)")
	}
	var pkgs []string
	if err := json.Unmarshal(rawList, &pkgs); err != nil {
		return fmt.Errorf("apps blocked must be an array of package names")
	}
	if len(pkgs) > MaxBlockedApps {
		return fmt.Errorf("apps blocked must hold at most %d packages", MaxBlockedApps)
	}
	seen := make(map[string]bool, len(pkgs))
	for _, p := range pkgs {
		if !validPackageName(p) {
			return fmt.Errorf("apps blocked entry %q is not a valid package name", p)
		}
		if protectedPackages[p] {
			return fmt.Errorf("apps blocked entry %q cannot be blocked (the agent or the platform itself)", p)
		}
		if seen[p] {
			return fmt.Errorf("apps blocked repeats %q", p)
		}
		seen[p] = true
	}
	return nil
}

func validateKiosk(raw json.RawMessage) error {
	obj, err := object(raw)
	if err != nil {
		return fmt.Errorf("kiosk %w", err)
	}
	if err := checkKeys(obj, "allowlist", "items", "model_overrides", "prerequisites", "exit_pin", "layout"); err != nil {
		return fmt.Errorf("kiosk %w", err)
	}
	if rawPin, ok := obj["exit_pin"]; ok {
		if err := validateExitPin(rawPin); err != nil {
			return err
		}
	}
	if rawLayout, ok := obj["layout"]; ok {
		if err := validateKioskLayout(rawLayout); err != nil {
			return err
		}
	}
	rawList, hasAllowlist := obj["allowlist"]
	rawItems, hasItems := obj["items"]
	if !hasAllowlist && !hasItems {
		return fmt.Errorf("kiosk allowlist or items is required")
	}
	if hasAllowlist {
		var pkgs []string
		if err := json.Unmarshal(rawList, &pkgs); err != nil || pkgs == nil {
			return fmt.Errorf("kiosk allowlist must be an array of package names")
		}
		if len(pkgs) > MaxKioskPackages {
			return fmt.Errorf("kiosk allowlist must hold at most %d packages", MaxKioskPackages)
		}
		seen := make(map[string]bool, len(pkgs))
		for _, p := range pkgs {
			if !validPackageName(p) {
				return fmt.Errorf("kiosk allowlist entry %q is not a valid package name", p)
			}
			if seen[p] {
				return fmt.Errorf("kiosk allowlist repeats %q", p)
			}
			seen[p] = true
		}
	}
	var parsedItems []KioskItem
	if hasItems {
		if err := validateKioskItems(rawItems); err != nil {
			return err
		}
		_ = json.Unmarshal(rawItems, &parsedItems)
		if rawLayout, ok := obj["layout"]; ok {
			var layout struct {
				Mode string `json:"mode"`
			}
			if json.Unmarshal(rawLayout, &layout) == nil && layout.Mode == "single" {
				if len(parsedItems) > 1 {
					return fmt.Errorf("kiosk single mode allows at most 1 item")
				}
			}
		}
	}
	if rawOverrides, ok := obj["model_overrides"]; ok {
		if err := validateKioskModelOverrides(rawOverrides); err != nil {
			return err
		}
	}
	if rawPrereqs, ok := obj["prerequisites"]; ok {
		if err := validateKioskPrerequisites(rawPrereqs, hasItems, parsedItems); err != nil {
			return err
		}
	}
	return nil
}

func validateKioskPrerequisites(raw json.RawMessage, hasItems bool, items []KioskItem) error {
	var rawPrereqs []json.RawMessage
	if err := json.Unmarshal(raw, &rawPrereqs); err != nil || rawPrereqs == nil {
		return fmt.Errorf("kiosk prerequisites must be an array")
	}
	if len(rawPrereqs) > MaxKioskPrerequisites {
		return fmt.Errorf("kiosk prerequisites must hold at most %d entries", MaxKioskPrerequisites)
	}
	if len(rawPrereqs) > 0 && !hasItems {
		return fmt.Errorf("kiosk prerequisites requires items")
	}
	activePkgs := make(map[string]bool, len(items))
	activeCats := make(map[string]bool, len(items))
	for _, it := range items {
		switch it.Type {
		case "package":
			activePkgs[it.Package] = true
		case "category":
			activeCats[it.Category] = true
		}
	}
	type prereqKey struct{ forType, target string }
	seen := make(map[prereqKey]bool, len(rawPrereqs))
	for _, rawPrereq := range rawPrereqs {
		prObj, err := object(rawPrereq)
		if err != nil {
			return fmt.Errorf("kiosk prerequisites entry %w", err)
		}
		rawType, ok := prObj["for_type"]
		if !ok {
			return fmt.Errorf("kiosk prerequisites entry for_type is required")
		}
		var forType string
		if err := json.Unmarshal(rawType, &forType); err != nil {
			return fmt.Errorf("kiosk prerequisites entry for_type must be package or category")
		}
		rawReleaseID, ok := prObj["release_id"]
		if !ok {
			return fmt.Errorf("kiosk prerequisites release_id is required")
		}
		var releaseID string
		if err := json.Unmarshal(rawReleaseID, &releaseID); err != nil || !ids.IsUUID(releaseID) {
			return fmt.Errorf("kiosk prerequisites release_id must be a valid UUID")
		}
		switch forType {
		case "package":
			if err := checkKeys(prObj, "for_type", "package", "release_id"); err != nil {
				return fmt.Errorf("kiosk prerequisites entry %w", err)
			}
			rawPkg, ok := prObj["package"]
			if !ok {
				return fmt.Errorf("kiosk prerequisites package is required")
			}
			var pkg string
			if err := json.Unmarshal(rawPkg, &pkg); err != nil || !validPackageName(pkg) {
				return fmt.Errorf("kiosk prerequisites package %q is not a valid package name", pkg)
			}
			if protectedPackages[pkg] {
				return fmt.Errorf("kiosk prerequisites package %q is protected", pkg)
			}
			if !activePkgs[pkg] {
				return fmt.Errorf("kiosk prerequisites package %q is not in kiosk items", pkg)
			}
			k := prereqKey{forType: "package", target: pkg}
			if seen[k] {
				return fmt.Errorf("kiosk prerequisites repeats package %q", pkg)
			}
			seen[k] = true
		case "category":
			if err := checkKeys(prObj, "for_type", "category", "release_id"); err != nil {
				return fmt.Errorf("kiosk prerequisites entry %w", err)
			}
			rawCat, ok := prObj["category"]
			if !ok {
				return fmt.Errorf("kiosk prerequisites category is required")
			}
			var cat string
			if err := json.Unmarshal(rawCat, &cat); err != nil || !IsValidKioskCategory(cat) {
				return fmt.Errorf("kiosk prerequisites category %q is unsupported", cat)
			}
			if !activeCats[cat] {
				return fmt.Errorf("kiosk prerequisites category %q is not in kiosk items", cat)
			}
			k := prereqKey{forType: "category", target: cat}
			if seen[k] {
				return fmt.Errorf("kiosk prerequisites repeats category %q", cat)
			}
			seen[k] = true
		default:
			return fmt.Errorf("kiosk prerequisites entry for_type must be package or category")
		}
	}
	return nil
}

func validateKioskItems(raw json.RawMessage) error {
	var rawItems []json.RawMessage
	if err := json.Unmarshal(raw, &rawItems); err != nil || rawItems == nil {
		return fmt.Errorf("kiosk items must be an array")
	}
	if len(rawItems) > MaxKioskPackages {
		return fmt.Errorf("kiosk items must hold at most %d entries", MaxKioskPackages)
	}
	seenPkgs := make(map[string]bool, len(rawItems))
	seenCats := make(map[string]bool, len(KioskCategories))
	for _, rawItem := range rawItems {
		itemObj, err := object(rawItem)
		if err != nil {
			return fmt.Errorf("kiosk items entry %w", err)
		}
		rawType, ok := itemObj["type"]
		if !ok {
			return fmt.Errorf("kiosk items entry type is required")
		}
		var itemType string
		if err := json.Unmarshal(rawType, &itemType); err != nil {
			return fmt.Errorf("kiosk items entry type must be package or category")
		}
		switch itemType {
		case "package":
			if err := checkKeys(itemObj, "type", "package"); err != nil {
				return fmt.Errorf("kiosk items entry %w", err)
			}
			rawPkg, ok := itemObj["package"]
			if !ok {
				return fmt.Errorf("kiosk items package is required")
			}
			var pkg string
			if err := json.Unmarshal(rawPkg, &pkg); err != nil || !validPackageName(pkg) {
				return fmt.Errorf("kiosk items package %q is not a valid package name", pkg)
			}
			if seenPkgs[pkg] {
				return fmt.Errorf("kiosk items repeats package %q", pkg)
			}
			seenPkgs[pkg] = true
		case "category":
			if err := checkKeys(itemObj, "type", "category"); err != nil {
				return fmt.Errorf("kiosk items entry %w", err)
			}
			rawCat, ok := itemObj["category"]
			if !ok {
				return fmt.Errorf("kiosk items category is required")
			}
			var cat string
			if err := json.Unmarshal(rawCat, &cat); err != nil || !IsValidKioskCategory(cat) {
				return fmt.Errorf("kiosk items category %q is unsupported", cat)
			}
			if seenCats[cat] {
				return fmt.Errorf("kiosk items repeats category %q", cat)
			}
			seenCats[cat] = true
		default:
			return fmt.Errorf("kiosk items entry type must be package or category")
		}
	}
	return nil
}

func validateKioskModelOverrides(raw json.RawMessage) error {
	var rawOverrides []json.RawMessage
	if err := json.Unmarshal(raw, &rawOverrides); err != nil || rawOverrides == nil {
		return fmt.Errorf("kiosk model_overrides must be an array")
	}
	if len(rawOverrides) > MaxKioskModelOverrides {
		return fmt.Errorf("kiosk model_overrides must hold at most %d entries", MaxKioskModelOverrides)
	}
	type overrideKey struct{ manufacturer, model, category string }
	seen := make(map[overrideKey]bool, len(rawOverrides))
	for _, rawOv := range rawOverrides {
		ovObj, err := object(rawOv)
		if err != nil {
			return fmt.Errorf("kiosk model_overrides entry %w", err)
		}
		if err := checkKeys(ovObj, "manufacturer", "model", "category", "package"); err != nil {
			return fmt.Errorf("kiosk model_overrides entry %w", err)
		}
		readTrimmed := func(field string) (string, error) {
			v, ok := ovObj[field]
			if !ok {
				return "", fmt.Errorf("kiosk model_overrides %s is required", field)
			}
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				return "", fmt.Errorf("kiosk model_overrides %s must be a string", field)
			}
			trimmed := strings.TrimSpace(s)
			if trimmed == "" || utf8.RuneCountInString(trimmed) > MaxManufacturerLength {
				return "", fmt.Errorf("kiosk model_overrides %s must be 1..%d characters", field, MaxManufacturerLength)
			}
			return trimmed, nil
		}
		mfr, err := readTrimmed("manufacturer")
		if err != nil {
			return err
		}
		model, err := readTrimmed("model")
		if err != nil {
			return err
		}
		rawCat, ok := ovObj["category"]
		if !ok {
			return fmt.Errorf("kiosk model_overrides category is required")
		}
		var cat string
		if err := json.Unmarshal(rawCat, &cat); err != nil || !IsValidKioskCategory(cat) {
			return fmt.Errorf("kiosk model_overrides category %q is unsupported", cat)
		}
		rawPkg, ok := ovObj["package"]
		if !ok {
			return fmt.Errorf("kiosk model_overrides package is required")
		}
		var pkg string
		if err := json.Unmarshal(rawPkg, &pkg); err != nil || !validPackageName(pkg) {
			return fmt.Errorf("kiosk model_overrides package %q is not a valid package name", pkg)
		}
		if protectedPackages[pkg] {
			return fmt.Errorf("kiosk model_overrides package %q cannot be used as an override", pkg)
		}
		key := overrideKey{
			manufacturer: strings.ToLower(mfr),
			model:        strings.ToLower(model),
			category:     cat,
		}
		if seen[key] {
			return fmt.Errorf("kiosk model_overrides repeats (%s, %s, %s)", mfr, model, cat)
		}
		seen[key] = true
	}
	return nil
}

// Kiosk exit PIN bounds (ADR 0055): PBKDF2-HMAC-SHA256 with a 16-byte salt and a 32-byte
// derived key. The dashboard derives it in the browser; the plain PIN never reaches the
// server or the policy, only this verifier does.
const (
	ExitPinMinIterations = 100_000
	ExitPinMaxIterations = 2_000_000
)

func validateExitPin(raw json.RawMessage) error {
	obj, err := object(raw)
	if err != nil {
		return fmt.Errorf("kiosk exit_pin %w", err)
	}
	if err := checkKeys(obj, "salt", "hash", "iterations"); err != nil {
		return fmt.Errorf("kiosk exit_pin %w", err)
	}
	decode := func(field string, size int) error {
		var s string
		if err := json.Unmarshal(obj[field], &s); err != nil {
			return fmt.Errorf("kiosk exit_pin %s must be base64", field)
		}
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil || len(b) != size {
			return fmt.Errorf("kiosk exit_pin %s must be %d bytes of base64", field, size)
		}
		return nil
	}
	if err := decode("salt", 16); err != nil {
		return err
	}
	if err := decode("hash", 32); err != nil {
		return err
	}
	n, err := jsonNumber(obj["iterations"])
	if err != nil || n < ExitPinMinIterations || n > ExitPinMaxIterations {
		return fmt.Errorf("kiosk exit_pin iterations must be an integer between %d and %d", ExitPinMinIterations, ExitPinMaxIterations)
	}
	return nil
}

const MaxKioskHeaderTitle = 28

func isLiteralBool(raw json.RawMessage) bool {
	s := string(bytes.TrimSpace(raw))
	return s == "true" || s == "false"
}

func validateKioskLayout(raw json.RawMessage) error {
	obj, err := object(raw)
	if err != nil {
		return fmt.Errorf("kiosk layout %w", err)
	}
	if err := checkKeys(obj, "mode", "columns", "tile", "wallpaper", "header_title", "show_logo", "strip"); err != nil {
		return fmt.Errorf("kiosk layout %w", err)
	}
	if v, ok := obj["mode"]; ok {
		var mode string
		if err := json.Unmarshal(v, &mode); err != nil || (mode != "multi" && mode != "single") {
			return fmt.Errorf("kiosk layout mode must be multi or single")
		}
	}
	if v, ok := obj["columns"]; ok {
		cols, err := jsonNumber(v)
		if err != nil || cols < 2 || cols > 4 {
			return fmt.Errorf("kiosk layout columns must be an integer between 2 and 4")
		}
	}
	if v, ok := obj["tile"]; ok {
		var tile string
		if err := json.Unmarshal(v, &tile); err != nil || (tile != "m" && tile != "l") {
			return fmt.Errorf("kiosk layout tile must be m or l")
		}
	}
	if v, ok := obj["wallpaper"]; ok {
		var wp string
		if err := json.Unmarshal(v, &wp); err != nil || (wp != "paper" && wp != "graphite" && wp != "blueprint") {
			return fmt.Errorf("kiosk layout wallpaper must be paper, graphite or blueprint")
		}
	}
	if v, ok := obj["header_title"]; ok {
		var title string
		if err := json.Unmarshal(v, &title); err != nil || len(bytes.TrimSpace(v)) == 0 || string(bytes.TrimSpace(v)) == "null" {
			return fmt.Errorf("kiosk layout header_title must be a string")
		}
		if utf8.RuneCountInString(title) > MaxKioskHeaderTitle {
			return fmt.Errorf("kiosk layout header_title must be at most %d characters", MaxKioskHeaderTitle)
		}
	}
	if v, ok := obj["show_logo"]; ok {
		if !isLiteralBool(v) {
			return fmt.Errorf("kiosk layout show_logo must be true or false")
		}
	}
	if v, ok := obj["strip"]; ok {
		stripObj, err := object(v)
		if err != nil {
			return fmt.Errorf("kiosk layout strip %w", err)
		}
		if err := checkKeys(stripObj, "operator", "battery", "wifi", "clock", "end_shift"); err != nil {
			return fmt.Errorf("kiosk layout strip %w", err)
		}
		for k, val := range stripObj {
			if !isLiteralBool(val) {
				return fmt.Errorf("kiosk layout strip %s must be true or false", k)
			}
		}
	}
	return nil
}

// validateOemConfig accepts the OEM-config rule (row 23): a target package and a flat map
// of primitive restrictions. Nested arrays/objects are deliberately rejected — the agent
// cannot represent them as a Bundle value, so accepting them would be a silent no-op.
func validateOemConfig(raw json.RawMessage) error {
	obj, err := object(raw)
	if err != nil {
		return fmt.Errorf("oem_config %w", err)
	}
	if err := checkKeys(obj, "package", "restrictions"); err != nil {
		return fmt.Errorf("oem_config %w", err)
	}
	rawPkg, ok := obj["package"]
	if !ok {
		return fmt.Errorf("oem_config package is required")
	}
	var pkg string
	if err := json.Unmarshal(rawPkg, &pkg); err != nil || !validPackageName(pkg) {
		return fmt.Errorf("oem_config package must be a valid package name")
	}
	rawRest, ok := obj["restrictions"]
	if !ok {
		return fmt.Errorf("oem_config restrictions is required (use {} to clear)")
	}
	var restrictions map[string]json.RawMessage
	if err := json.Unmarshal(rawRest, &restrictions); err != nil {
		return fmt.Errorf("oem_config restrictions must be a JSON object")
	}
	if len(restrictions) > 100 {
		return fmt.Errorf("oem_config restrictions must hold at most 100 keys")
	}
	for k, v := range restrictions {
		if k == "" || len(k) > 200 {
			return fmt.Errorf("oem_config restriction key %q is invalid", k)
		}
		var probe any
		dec := json.NewDecoder(bytes.NewReader(v))
		dec.UseNumber()
		if err := dec.Decode(&probe); err != nil {
			return fmt.Errorf("oem_config restriction %q must be a JSON value", k)
		}
		switch probe.(type) {
		case string, bool, json.Number:
		default:
			return fmt.Errorf("oem_config restriction %q must be a string, number or boolean (nested values are unsupported)", k)
		}
	}
	return nil
}

func validatePassword(raw json.RawMessage) error {
	obj, err := object(raw)
	if err != nil {
		return fmt.Errorf("password %w", err)
	}
	if err := checkKeys(obj, "min_length", "quality"); err != nil {
		return fmt.Errorf("password %w", err)
	}
	rawQuality, ok := obj["quality"]
	if !ok {
		return fmt.Errorf("password quality is required")
	}
	var quality string
	if err := json.Unmarshal(rawQuality, &quality); err != nil {
		return fmt.Errorf("password quality must be one of none, something, numeric, alphabetic, alphanumeric, complex")
	}
	if !passwordQualities[quality] {
		return fmt.Errorf("password quality must be one of none, something, numeric, alphabetic, alphanumeric, complex")
	}
	length := 0
	if rawLen, ok := obj["min_length"]; ok {
		n, err := jsonNumber(rawLen)
		if err != nil {
			return fmt.Errorf("password min_length must be an integer between %d and %d", MinPasswordLength, MaxPasswordLength)
		}
		length = n
		if length < MinPasswordLength || length > MaxPasswordLength {
			return fmt.Errorf("password min_length must be an integer between %d and %d", MinPasswordLength, MaxPasswordLength)
		}
	}
	if quality == "none" && length != 0 {
		return fmt.Errorf("password min_length needs a quality other than none")
	}
	return nil
}

// jsonNumber reads a JSON number that must be an integer; "8", not 8.0, "8" or true.
func jsonNumber(raw json.RawMessage) (int, error) {
	if len(raw) == 0 || (raw[0] != '-' && (raw[0] < '0' || raw[0] > '9')) {
		return 0, fmt.Errorf("not a JSON number")
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0, err
	}
	i, err := n.Int64()
	if err != nil {
		return 0, err
	}
	return int(i), nil
}

// validPackageName mirrors what an Android applicationId can look like: dot-separated
// labels of letters, digits and underscores, starting with a letter. setLockTaskPackages
// accepts anything, so this check is about catching editor typos, not platform rules.
func validPackageName(p string) bool {
	if p == "" || len(p) > MaxPackageLength {
		return false
	}
	start := true
	for _, r := range p {
		switch {
		case r == '.':
			if start {
				return false
			}
			start = true
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
			start = false
		case r >= '0' && r <= '9', r == '_':
			if start {
				return false
			}
		default:
			return false
		}
	}
	return !start
}
