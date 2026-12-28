package store

import (
	"context"
	"errors"
	"time"
)

// ErrInvalidToken is returned when a page token cannot be decoded.
var ErrInvalidToken = errors.New("invalid page token")

// ErrInvalidTenant is returned when the tenant scope is not a UUID.
var ErrInvalidTenant = errors.New("tenant id must be a UUID")

// ErrInvalidFilter is returned when a list filter is malformed (e.g. a device id that is
// not a UUID). The HTTP layer answers 400; the guard keeps direct store callers honest.
var ErrInvalidFilter = errors.New("filter is malformed")

// ErrTenantNotFound is returned when the session's tenant has no row, which means the
// session outlived its tenant rather than that the caller asked for someone else's.
var ErrTenantNotFound = errors.New("tenant not found")

// ErrSeatLimitReached is returned by enrollment when the tenant's activated license has
// no seat left (ADR 0008). The HTTP layer answers 403 naming the limit.
var ErrSeatLimitReached = errors.New("seat limit reached")

// ErrAlertNotFound and ErrAlertResolved describe acknowledge outcomes. The resolution is
// deliberately an error: acknowledging a resolved alert would be a silent second write.
var ErrAlertNotFound = errors.New("alert not found")
var ErrAlertResolved = errors.New("alert is already resolved")

// ErrForbidden is returned when the caller's role lacks the required capability.
var ErrForbidden = errors.New("forbidden")

// Filter narrows a device listing. An empty field means "no filter".
type Filter struct {
	SiteID  string
	GroupID string
	// Query matches a substring of the serial number, model, device id or Wi-Fi MAC
	// (case-insensitive), and of IMEI/MEID only when MatchIdentifiers is set.
	Query string
	// MatchIdentifiers lets Query match IMEI/MEID. Only callers allowed to read those
	// identifiers (devices.manage) set it; otherwise a hit would confirm a hidden value.
	MatchIdentifiers bool
	// Releasing lists the retired devices still waiting to lift their restrictions instead
	// of the fleet.
	Releasing bool
}

// Device is the read model exposed to the dashboard. Compliance is derived by the
// server from telemetry; it is never written by clients.
type Device struct {
	ID               string
	TenantID         string
	SiteID           string
	GroupID          string
	Name             string
	Platform         string
	ConnectionState  string
	ComplianceState  string
	AttentionReasons []string
	LastSeenAt       *time.Time
	SerialNumber     *string
	BatteryPercent   *int
	AgentVersion     *string
	AgentVersionCode *int64
	// Hardware facts (roadmap Fase 1): what the device reported at enrollment and the
	// newest heartbeat. Nil until an agent that knows the field reports it.
	Manufacturer      *string
	Model             *string
	OsVersion         *string
	SdkInt            *int
	SecurityPatch     *string
	BatteryCycleCount *int
	// Identity and network inventory (Task 19). The API hides IMEI/MEID from roles
	// without devices.manage.
	IMEI, MEID, WifiMAC, WifiSSID, IPAddress, Carrier *string
	SignalDBM                                         *int
	PolicyVersionSeen                                 *uint64
	// AppliedPolicyVersion, PolicyApplyState and PolicyApplyDetail are the agent's
	// enforcement report (ADR 0041). Detail is the raw jsonb object, already shaped and
	// validated by the server at heartbeat time.
	AppliedPolicyVersion *uint64
	PolicyApplyState     *string
	PolicyApplyDetail    []byte
	// Live device credential (mTLS, ADR 0032/0043): kind, expiry and the VERIFIED
	// attestation facts the server recorded at enrollment/rekey. Nil while the device
	// still authenticates with a bearer or has no live credential.
	CredentialKind        *string
	CredentialNotAfter    *time.Time
	CredentialKeyLevel    *string
	CredentialAttestation []byte
	// CurrentShift is the open shift_session of the device with its operator identity
	// (ADR 0009 custody). Only the single-device read fills it; the HTTP layer redacts it
	// for roles without custody.read (ADR 0047), so callers must not assume it is always set.
	CurrentShift *ActiveShift
	// HolderPresent mirrors CurrentShift != nil without the operator identity, so the
	// device list can answer "is someone holding this?" truthfully without fetching PII.
	HolderPresent bool
	// ControlAvailable tracks whether the device's accessibility remote-control service
	// was enabled on its latest heartbeat (Task 23).
	ControlAvailable bool
	// RetiredAt is set once an admin retired the device (migration 0038). Only the
	// single-device read returns retired devices; the list leaves them out.
	RetiredAt *time.Time
	// ReleaseState is "pending" or "done" for a two-stage release and empty otherwise;
	// ReleaseDeadline is when the pending device's credential expires (ADR 0067).
	ReleaseState    string
	ReleaseDeadline *time.Time
	// KioskPausedUntil is the expiry of an active admin-PIN kiosk exit pause (migration 0060).
	KioskPausedUntil *time.Time
	// RetireOnWipe is true while the active device has an active or grace-period wipe command with retire_on_wipe=true.
	RetireOnWipe bool
	// AgentCapabilities is the newest capability set the agent reported (migration 0057).
	// The read path uses it to correct a one-app kiosk report the agent cannot really hold.
	AgentCapabilities []string
}

// ActiveShift is the operator currently holding a device.
type ActiveShift struct {
	OperatorEmployeeID string
	OperatorName       string
	StartedAt          time.Time
}

// PageResult carries one page plus an opaque token for the next one.
type PageResult struct {
	Devices   []Device
	NextToken string
}

// Reader is the narrow read interface the HTTP layer depends on.
type Reader interface {
	ListDevices(ctx context.Context, tenantID string, f Filter, pageSize int, pageToken string) (PageResult, error)
}

// CredentialSummaryReader is an optional extension for the certificate-health card (the
// dashboard works without it: expiries are returned, counts stay null).
type CredentialSummaryReader interface {
	CredentialExpirySummary(ctx context.Context, tenantID string) (CredentialExpiry, error)
}

// DeviceDetailReader is an optional extension for a single-device read. Kept separate from
// Reader so existing narrow test/demo readers need not implement detail semantics.
type DeviceDetailReader interface {
	GetDevice(ctx context.Context, tenantID, deviceID string) (Device, error)
}

// DeviceGroupMover moves an active device to another group within the same site.
type DeviceGroupMover interface {
	MoveDeviceGroup(ctx context.Context, tenantID, deviceID, targetGroupID string, actor AuditActor, now time.Time) (Device, error)
}

// DeviceLocationReader is an optional extension for a device's recorded location fixes
// (T10). Optional for the same reason: the dashboard degrades to no location tab when the
// store cannot read them.
type DeviceLocationReader interface {
	ListDeviceLocations(ctx context.Context, tenantID, deviceID string, limit int) ([]DeviceLocation, error)
}

// DeviceLocation is one recorded fix. Lat/Lng are the validated payload of a `location`
// device_event; accuracy is present only when the device reported it.
type DeviceLocation struct {
	Lat        float64   `json:"lat"`
	Lng        float64   `json:"lng"`
	AccuracyM  *float64  `json:"accuracy_m,omitempty"`
	OccurredAt time.Time `json:"occurred_at"`
}
