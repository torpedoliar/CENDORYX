// Unit check for the LicenseCard status mapping. Run (from web/): node dev/license-view.test.mjs
import assert from 'node:assert/strict'
import { licenseView, daysUntil } from '../src/lib/licenseView.ts'

const L = (state, extra = {}) => ({ configured: true, state, devices_used: 0, ...extra })
assert.equal(licenseView(null, false), 'loading')
assert.equal(licenseView(null, true), 'error')
assert.equal(licenseView(L('valid'), false), 'active')
assert.equal(licenseView(L('grace'), false), 'active')
assert.equal(licenseView(L('expired'), false), 'expired')
assert.equal(licenseView(L('revoked'), false), 'revoked')
assert.equal(licenseView(L('invalid'), false), 'invalid')
assert.equal(licenseView(L('unavailable'), false), 'error')
assert.equal(licenseView(L('unlicensed', { server_url: 'https://ls.example' }), false), 'pending')
assert.equal(licenseView(L('none', { server_url: 'https://ls.example' }), false), 'pending')
assert.equal(licenseView(L('unlicensed'), false), 'none')
assert.equal(daysUntil('2027-01-10T00:00:00Z', Date.parse('2027-01-01T00:00:00Z')), 9)
assert.equal(daysUntil('nope'), null)
console.log('ok: license view mapping')
