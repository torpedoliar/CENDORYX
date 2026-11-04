/**
 * The roles the server grants custody.read (server/internal/auth/rbac.go, ADR 0046).
 * The server is the enforcement boundary — this only decides whether a panel renders.
 */
export const CUSTODY_READ_ROLES: ReadonlySet<string> = new Set(['owner', 'admin', 'operator_manager'])
