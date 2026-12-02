// Shared RFC 6238 TOTP helper for Playwright dev harnesses.
// Computing from CENDORYX_TOTP_SECRET at form-submit time avoids 30 s window expiry
// when browser startup, Vite cold transform, or negative checks delay sign-in.
const crypto = require('node:crypto');

const ALPHABET = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';

function decodeBase32(secret) {
  const norm = String(secret || '').replace(/[\s=]+/g, '').toUpperCase();
  if (!norm) throw new Error('TOTP secret is empty');
  let bits = '';
  for (const ch of norm) {
    const idx = ALPHABET.indexOf(ch);
    if (idx < 0) throw new Error(`invalid base32 character in TOTP secret: ${ch}`);
    bits += idx.toString(2).padStart(5, '0');
  }
  const bytes = new Uint8Array(Math.floor(bits.length / 8));
  for (let i = 0; i < bytes.length; i++) {
    bytes[i] = parseInt(bits.slice(i * 8, i * 8 + 8), 2);
  }
  return Buffer.from(bytes);
}

/** Compute the 6-digit RFC 6238 TOTP code (SHA-1, 30 s step) for `secret` at `at` ms. */
function totp(secret, at = Date.now()) {
  const key = decodeBase32(secret);
  const counter = Buffer.alloc(8);
  counter.writeBigUInt64BE(BigInt(Math.floor(at / 30000)));
  const h = crypto.createHmac('sha1', key).update(counter).digest();
  const o = h[h.length - 1] & 0xf;
  return String((h.readUInt32BE(o) & 0x7fffffff) % 1000000).padStart(6, '0');
}

function hasTotpInput(cliCode, env = process.env) {
  return Boolean(
    (env.CENDORYX_TOTP_SECRET || '').trim() ||
    (cliCode || '').trim() ||
    (env.CENDORYX_TOTP || '').trim(),
  );
}

/** Return a fresh TOTP code from CENDORYX_TOTP_SECRET when set, else the static code. */
function resolveTotpCode(cliCode, env = process.env) {
  const secret = (env.CENDORYX_TOTP_SECRET || '').trim();
  if (secret) return totp(secret);
  const code = (cliCode || env.CENDORYX_TOTP || '').trim();
  if (!code) throw new Error('missing TOTP code or CENDORYX_TOTP_SECRET');
  return code;
}

module.exports = { totp, hasTotpInput, resolveTotpCode };
