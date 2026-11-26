package auth

// Role is an administrative role inside one tenant.
type Role string

const (
	RoleOwner           Role = "owner"
	RoleAdmin           Role = "admin"
	RoleOperatorManager Role = "operator_manager"
	RoleHelpdesk        Role = "helpdesk"
	RoleViewer          Role = "viewer"
)

// Capability is a single permission checked at the operation boundary.
type Capability string

const (
	CapDevicesRead   Capability = "devices.read"
	CapDevicesManage Capability = "devices.manage"
	CapPoliciesWrite Capability = "policies.write"
	CapPeopleManage  Capability = "people.manage"
	CapSettingsWrite Capability = "settings.write"
	CapReportsRead   Capability = "reports.read"
	CapCustodyRead   Capability = "custody.read"
	CapAlertsRead    Capability = "alerts.read"
	CapAlertsAck     Capability = "alerts.acknowledge"
	CapAuditRead     Capability = "audit.read"
	// Reserved for the parallel work streams (docs/workplan-parallel.md).
	CapDevicesCommand  Capability = "devices.command"
	CapPoliciesPublish Capability = "policies.publish"
	CapEnrollmentIssue Capability = "enrollment.issue"
	// CapDevicesRetire takes a device out of the fleet (revokes its credentials, frees its
	// seat). It is the inverse of enrollment, so it follows enrollment.issue: owner and admin.
	CapDevicesRetire Capability = "devices.retire"
	// CapOrgManage creates, edits and deletes sites and device groups (pilot plan Task 6).
	CapOrgManage Capability = "org.manage"
	// CapAdminsManage creates admins, changes their role, deactivates them and hands out
	// password reset links. Owner only: whoever holds it can make themselves anything.
	CapAdminsManage Capability = "admins.manage"
	// CapRemoteControl starts and views live remote screen sessions (pilot plan Task 22).
	CapRemoteControl Capability = "remote.control"
)

// capabilities mirrors the approved role matrix (docs/glossary.md).
var capabilities = map[Role]map[Capability]bool{
	RoleOwner: {
		CapDevicesRead: true, CapDevicesManage: true, CapPoliciesWrite: true,
		CapPeopleManage: true, CapSettingsWrite: true, CapReportsRead: true,
		CapCustodyRead: true,
		CapAlertsRead:  true, CapAlertsAck: true, CapAuditRead: true,
		CapDevicesCommand: true, CapPoliciesPublish: true, CapEnrollmentIssue: true,
		CapDevicesRetire: true, CapOrgManage: true, CapAdminsManage: true, CapRemoteControl: true,
	},
	RoleAdmin: {
		CapDevicesRead: true, CapDevicesManage: true, CapPoliciesWrite: true,
		CapPeopleManage: true, CapReportsRead: true, CapCustodyRead: true,
		CapAlertsRead: true, CapAlertsAck: true, CapAuditRead: true,
		CapDevicesCommand: true, CapPoliciesPublish: true, CapEnrollmentIssue: true,
		CapDevicesRetire: true, CapOrgManage: true, CapRemoteControl: true,
	},
	RoleOperatorManager: {CapDevicesRead: true, CapPeopleManage: true, CapReportsRead: true, CapCustodyRead: true, CapAlertsRead: true, CapAlertsAck: true},
	RoleHelpdesk:        {CapDevicesRead: true, CapDevicesManage: true, CapReportsRead: true, CapAlertsRead: true, CapAlertsAck: true, CapDevicesCommand: true, CapRemoteControl: true},
	RoleViewer:          {CapDevicesRead: true, CapReportsRead: true, CapAlertsRead: true},
}

// ParseRole validates a stored role value.
func ParseRole(s string) (Role, bool) {
	r := Role(s)
	_, ok := capabilities[r]
	return r, ok
}

// Can reports whether the role holds the capability.
// Unknown roles and capabilities are denied (fail closed).
func (r Role) Can(c Capability) bool {
	granted, ok := capabilities[r]
	if !ok {
		return false
	}
	return granted[c]
}
