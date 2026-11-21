/**
 * Kiosk exit PIN verifier (ADR 0055): PBKDF2-HMAC-SHA256 derived in the browser, so the
 * plain PIN never reaches the server, the policy or the device. The agent checks a typed
 * PIN against {salt, hash, iterations} with the same derivation.
 */
export const EXIT_PIN_ITERATIONS = 120_000

export type ExitPinVerifier = { salt: string; hash: string; iterations: number }

const toB64 = (bytes: Uint8Array) => btoa(String.fromCharCode(...bytes))

export function validExitPin(pin: string): boolean {
  return /^[0-9]{4,8}$/.test(pin)
}

export async function deriveExitPin(pin: string, iterations = EXIT_PIN_ITERATIONS, salt?: Uint8Array): Promise<ExitPinVerifier> {
  if (!crypto?.subtle) throw new Error('This browser context cannot derive the PIN (needs HTTPS or localhost).')
  const s = salt ?? crypto.getRandomValues(new Uint8Array(16))
  const key = await crypto.subtle.importKey('raw', new TextEncoder().encode(pin), 'PBKDF2', false, ['deriveBits'])
  const bits = await crypto.subtle.deriveBits({ name: 'PBKDF2', hash: 'SHA-256', salt: s as BufferSource, iterations }, key, 256)
  return { salt: toB64(s), hash: toB64(new Uint8Array(bits)), iterations }
}
