/**
 * The roles the server grants custody.read (server/internal/auth/rbac.go, ADR 0046).
 * The server is the enforcement boundary — this only decides whether a panel renders.
 */
export const CUSTODY_READ_ROLES: ReadonlySet<string> = new Set(['owner', 'admin', 'operator_manager'])

/** The roles the server grants audit.read (rbac.go). */
export const AUDIT_READ_ROLES: ReadonlySet<string> = new Set(['owner', 'admin'])

/** The roles the server grants people.manage (server/internal/auth/rbac.go). */
export const PEOPLE_MANAGE_ROLES: ReadonlySet<string> = new Set(['owner', 'admin', 'operator_manager'])

/** The roles the server grants policies.write/policies.publish (rbac.go, ADR 0029). */
export const POLICY_WRITE_ROLES: ReadonlySet<string> = new Set(['owner', 'admin'])

/** The roles the server grants devices.manage (rbac.go): APK uploads ride on it. */
export const DEVICES_MANAGE_ROLES: ReadonlySet<string> = new Set(['owner', 'admin', 'helpdesk'])

/** The roles the server grants enrollment.issue (rbac.go): tokens, ADB scripts and revoke. */
export const ENROLLMENT_ISSUE_ROLES: ReadonlySet<string> = new Set(['owner', 'admin'])

/** The roles the server grants devices.command (rbac.go): the Install action rides on it. */
export const DEVICES_COMMAND_ROLES: ReadonlySet<string> = new Set(['owner', 'admin', 'helpdesk'])

/** The roles the server grants org.manage (rbac.go, pilot Task 6): sites and groups. */
export const ORG_MANAGE_ROLES: ReadonlySet<string> = new Set(['owner', 'admin'])

/** The roles the server grants admins.manage (rbac.go, pilot Task 6): owner only. */
export const ADMINS_MANAGE_ROLES: ReadonlySet<string> = new Set(['owner'])

/** The roles the server grants alerts.acknowledge (rbac.go): everyone but viewer. */
export const ALERTS_ACK_ROLES: ReadonlySet<string> = new Set(['owner', 'admin', 'operator_manager', 'helpdesk'])
