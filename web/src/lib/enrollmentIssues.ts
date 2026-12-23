/** Which part of the server settings each enrollment configuration issue belongs to. */
export const SERVER_ISSUE_CODES = new Set(['agent_public_url_missing', 'agent_public_url_not_https', 'agent_public_url_localhost', 'spki_pins_missing'])
export const AGENT_ISSUE_CODES = new Set([
  'agent_apk_url_missing', 'agent_apk_url_not_https', 'agent_apk_url_localhost',
  'agent_apk_sha256_missing', 'agent_apk_ca_missing', 'agent_apk_private_ca_qr_unsupported',
  'agent_apk_signature_checksum_missing',
])
export const AGENT_NETWORK_CODES = new Set(['agent_apk_url_not_https', 'agent_apk_url_localhost', 'agent_apk_ca_missing', 'agent_apk_private_ca_qr_unsupported'])

/** Deep link to the tab and panel that fixes these issues; without it /settings opens the license tab. */
export function enrollmentFixSearch(issues: readonly { code: string }[] = []): { tab: 'server'; panel: 'network' | 'agent' } {
  const network = issues.some((i) => SERVER_ISSUE_CODES.has(i.code) || AGENT_NETWORK_CODES.has(i.code))
  return { tab: 'server', panel: !network && issues.some((i) => AGENT_ISSUE_CODES.has(i.code)) ? 'agent' : 'network' }
}
