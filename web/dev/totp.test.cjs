#!/usr/bin/env node
const assert = require('node:assert/strict');
const { totp, hasTotpInput, resolveTotpCode } = require('./totp.cjs');

// RFC 6238 Appendix B SHA-1 test vector ("12345678901234567890" base32-encoded), t = 59s -> 94287082 (6 digits: 287082).
assert.equal(totp('GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ', 59 * 1000), '287082');
// Whitespace and padding in base32 secrets match server/internal/auth/totp.go normalization.
assert.equal(totp(' gezdgnbv gy3tqojq gezdgnbv gy3tqojq==== ', 59 * 1000), '287082');

assert.equal(hasTotpInput('', {}), false);
assert.equal(hasTotpInput('123456', {}), true);
assert.equal(hasTotpInput('', { CENDORYX_TOTP: '123456' }), true);
assert.equal(hasTotpInput('', { CENDORYX_TOTP_SECRET: 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP' }), true);

// CENDORYX_TOTP_SECRET takes precedence so harnesses never use a stale CLI code.
const secret = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP';
const fresh = resolveTotpCode('000000', { CENDORYX_TOTP_SECRET: secret });
assert.match(fresh, /^\d{6}$/);
assert.equal(fresh, totp(secret));

assert.equal(resolveTotpCode('654321', {}), '654321');
assert.equal(resolveTotpCode('', { CENDORYX_TOTP: '112233' }), '112233');
assert.throws(() => totp('not-base32!!'), /invalid base32/);
assert.throws(() => resolveTotpCode('', {}), /missing TOTP/);

console.log('totp.test.cjs: all assertions passed');
