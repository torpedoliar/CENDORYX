// Local Windows lab only. Use fresh, migrated/seeded DBs and temporary binaries.
// Seed the MDM DBs with CENDORYX_SEED_ADMIN_2FA=off and set instance_admin=true on the seeded owner.
const assert = require('node:assert/strict')
const { spawn, execFileSync } = require('node:child_process')
const { createHmac } = require('node:crypto')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { performance } = require('node:perf_hooks')
const root = fs.mkdtempSync(path.join(os.tmpdir(), 'cendoryx-dr-'))
const pass = 'isolated-dr-operator-password'
const recovery = 'isolated-dr-recovery-passphrase'
const centralKey = Buffer.alloc(32, 17).toString('base64')
const processes = []
const db = (name,user='cendoryx_migrator') => `postgres://${user}:local-development-only@127.0.0.1:5432/${name}?sslmode=disable`
const prefix = process.env.T17_DB_PREFIX || 't17'
assert.match(prefix, /^t17[a-z0-9]*$/)
const pg = name => db(`${prefix}_${name}`)
const pgTool = (name,args,env={}) => execFileSync(path.join(process.env.T17_PG, `${name}.exe`),args,{ env:{...process.env,...env} })
const ca = 'http://127.0.0.1:17831', cb = 'http://127.0.0.1:17832', cc = 'http://127.0.0.1:17833'
const centralEnv = (name,port,key=centralKey) => ({CENDORYX_CENTRAL_DATABASE_URL:pg(name),CENDORYX_CENTRAL_MASTER_KEY:key,CENDORYX_CENTRAL_LISTEN_ADDR:`127.0.0.1:${port}`,CENDORYX_CENTRAL_PG_DUMP:path.join(process.env.T17_PG,'pg_dump.exe'),CENDORYX_CENTRAL_DATA_DIR:path.join(root,name)})
function start(binary,env,args=[]) {
  const log=fs.openSync(path.join(root,`process-${processes.length}.log`),'w')
  const p=spawn(process.env[binary],args,{env:{...process.env,...env},stdio:['ignore',log,log]});fs.closeSync(log);processes.push(p);return p
}
function cli(env,args) {return execFileSync(process.env.T17_CENTRAL,args,{env:{...process.env,...env},encoding:'utf8',stdio:['ignore','pipe','pipe']})}
async function stop(p) {if(p.exitCode!==null||p.signalCode!==null)return;const done=new Promise(r=>p.once('exit',r));p.kill();await done}
async function ready(base) {for(let i=0;i<75;i++){if((await fetch(base+'/readyz',{signal:AbortSignal.timeout(1000)}).catch(()=>null))?.ok)return;await new Promise(r=>setTimeout(r,250))}throw new Error('not ready: '+base)}
function describeValue(v) {
  if (v === null) return 'null'
  if (Array.isArray(v)) return 'array'
  return typeof v
}
function assertObject(v, label) {
  assert.ok(v !== null && typeof v === 'object' && !Array.isArray(v), `${label}: expected JSON object, got ${describeValue(v)}`)
  return v
}
function assertArray(v, label) {
  assert.ok(Array.isArray(v), `${label}: expected array, got ${describeValue(v)}`)
  return v
}
function assertNonEmptyString(v, label) {
  assert.ok(typeof v === 'string' && v.length > 0, `${label}: expected non-empty string, got ${describeValue(v)}`)
  return v
}
function assertBoolean(v, label) {
  assert.ok(typeof v === 'boolean', `${label}: expected boolean, got ${describeValue(v)}`)
  return v
}
async function call(base,route,status,data,cookie,method=data===undefined?'GET':'POST') {
  const r=await fetch(base+route,{method,headers:{'content-type':'application/json',...(cookie?{cookie}:{})},body:data===undefined?undefined:JSON.stringify(data),signal:AbortSignal.timeout(30000)})
  const text=await r.text();assert.equal(r.status,status,`${method} ${route}: ${r.status===status?'':text}`)
  if (status === 204) {
    assert.equal(text, '', `${method} ${route}: expected empty body for 204, got ${text}`)
    return {body:null,cookie:r.headers.get('set-cookie')?.split(';')[0]}
  }
  let body = null
  if (text) {
    try { body = JSON.parse(text) } catch (err) { assert.fail(`${method} ${route}: invalid JSON response (${err.message}): ${text}`) }
  }
  return {body,cookie:r.headers.get('set-cookie')?.split(';')[0]}
}
function otp(secret, step = Math.floor(Date.now()/30000)) {
  const bits=[...secret.replace(/=+$/,'')].map(c=>'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5,'0')).join('')
  const ctr=Buffer.alloc(8);ctr.writeBigUInt64BE(BigInt(step))
  const h=createHmac('sha1',Buffer.from(bits.match(/.{8}/g).map(b=>parseInt(b,2)))).update(ctr).digest()
  return String((h.readUInt32BE(h[19]&15)&0x7fffffff)%1000000).padStart(6,'0')
}
const usedTotpSteps = new Map()
async function nextOtp(secret) { // single-use steps; wait until the next one is inside the +-1 window
  const prev = usedTotpSteps.get(secret)
  const step = prev === undefined ? Math.floor(Date.now()/30000) - 1 : Math.max(prev + 1, Math.floor(Date.now()/30000))
  while (step > Math.floor(Date.now()/30000) + 1) await new Promise(r => setTimeout(r, 1000))
  usedTotpSteps.set(secret, step)
  return otp(secret, step)
}
function bootstrap(env) {
  const out = cli(env,['bootstrap-operator','--email','dr@example.invalid','--password',pass])
  const m = out.match(/TOTP_SECRET=(\S+)/)
  assert.ok(m, `bootstrap-operator output missing TOTP_SECRET: ${out}`)
  return m[1]
}
async function signIn(base,secret) {
  const res = await call(base,'/v1/auth/login',200,{email:'dr@example.invalid',password:pass,totp_code:await nextOtp(secret)})
  assertObject(res.body, 'POST /v1/auth/login')
  assertObject(res.body.operator, 'POST /v1/auth/login.operator')
  assertNonEmptyString(res.body.operator.id, 'POST /v1/auth/login.operator.id')
  assert.equal(res.body.totp_enrollment_required, false, 'POST /v1/auth/login.totp_enrollment_required')
  assertNonEmptyString(res.cookie, 'POST /v1/auth/login Set-Cookie')
  return res.cookie
}
async function main() {
  if (Date.now() % 30000 > 24000) await new Promise(r => setTimeout(r, 30050 - (Date.now() % 30000)))
  const ae=centralEnv('a',17831), be=centralEnv('b',17832), ce=centralEnv('c',17833,Buffer.alloc(32,18).toString('base64'))
  const secret=bootstrap(ae), conf=path.join(root,'a.conf')
  fs.writeFileSync(conf,Object.entries(ae).map(([k,v])=>`${k}=${v}\n`).join(''))
  const a=start('T17_CENTRAL',ae,['-config',conf]);await ready(ca)
  const ac=await signIn(ca,secret)
  const keys=async (base,cookie)=>{
    const body = assertObject((await call(base,'/v1/authority-keys',200,undefined,cookie)).body, 'GET /v1/authority-keys')
    const list = assertArray(body.keys, 'GET /v1/authority-keys.keys')
    assert.ok(list.length > 0, 'GET /v1/authority-keys.keys must not be empty')
    assertObject(list[0], 'GET /v1/authority-keys.keys[0]')
    assertNonEmptyString(list[0].key_id, 'GET /v1/authority-keys.keys[0].key_id')
    assertNonEmptyString(list[0].public_key, 'GET /v1/authority-keys.keys[0].public_key')
    return list
  }
  const [key]=await keys(ca,ac)
  const customer=assertObject((await call(ca,'/v1/customers',201,{name:'DR test'},ac)).body, 'POST /v1/customers')
  assertNonEmptyString(customer.id, 'POST /v1/customers.id')
  const mdms=[]
  for (const [i,label] of ['one','two'].entries()) {
    const port=17834+i, base=`http://127.0.0.1:${port}`
    start('T17_MDM',{CENDORYX_DATABASE_URL:db(`${prefix}_${label}`,'cendoryx_app'),CENDORYX_AUTH_ENABLED:'1',CENDORYX_LISTEN_ADDR:`127.0.0.1:${port}`,CENDORYX_LICENSE_PUBLIC_KEY:`${key.key_id}:${key.public_key}`,CENDORYX_MASTER_KEY:Buffer.alloc(32,40+i).toString('base64')})
    await ready(base)
    const loginRes=await call(base,'/v1/auth/login',200,{email:'owner@sinarlogam.example',password:'dev-password-change-me'})
    assertObject(loginRes.body, 'MDM POST /v1/auth/login')
    assertObject(loginRes.body.admin, 'MDM POST /v1/auth/login.admin')
    assertNonEmptyString(loginRes.body.admin.id, 'MDM POST /v1/auth/login.admin.id')
    const cookie=assertNonEmptyString(loginRes.cookie, 'MDM POST /v1/auth/login Set-Cookie')
    const codeBody=assertObject((await call(ca,'/v1/activation-codes',201,{customer_id:customer.id,edition:'enterprise',term:'monthly',seats:50,duration_months:1,valid_hours:24},ac)).body, 'POST /v1/activation-codes')
    const code=assertNonEmptyString(codeBody.code, 'POST /v1/activation-codes.code')
    await call(base,'/v1/instance/license',204,{action:'activate',url:ca,code},cookie)
    const state=assertObject((await call(base,'/v1/license',200,undefined,cookie)).body, 'MDM GET /v1/license')
    assert.equal(state.state,'valid','MDM GET /v1/license.state')
    assert.equal(state.seats,50,'MDM GET /v1/license.seats')
    assertNonEmptyString(state.instance_id,'MDM GET /v1/license.instance_id')
    mdms.push({base,cookie,id:state.instance_id})
  }
  assert.notEqual(mdms[0].id,mdms[1].id);console.log('PASS two independently activated installations')
  const backups=path.join(root,'backups')
  const putSettings=assertObject((await call(ca,'/v1/settings',200,{backup_dir:backups,backup_passphrase:recovery},ac,'PUT')).body, 'PUT /v1/settings')
  assert.equal(putSettings.backup_passphrase_set, true, 'PUT /v1/settings.backup_passphrase_set')
  assert.equal(putSettings.backup_dir, backups, 'PUT /v1/settings.backup_dir')
  const packBody=assertObject((await call(ca,'/v1/recovery-pack',200,{passphrase:recovery,password:pass,totp_code:await nextOtp(secret)},ac)).body, 'POST /v1/recovery-pack')
  const pack=assertObject(packBody.recovery_pack, 'POST /v1/recovery-pack.recovery_pack')
  const packPath=path.join(root,'recovery.json');fs.writeFileSync(packPath,JSON.stringify(pack))
  const backup=assertObject((await call(ca,'/v1/backups/run',201,{},ac)).body, 'POST /v1/backups/run')
  const zip=path.join(backups,assertNonEmptyString(backup.file_name, 'POST /v1/backups/run.file_name'))
  assert.equal(backup.status,'succeeded');assert.equal(require('node:crypto').createHash('sha256').update(fs.readFileSync(zip)).digest('hex'),assertNonEmptyString(backup.sha256, 'POST /v1/backups/run.sha256'))
  console.log('PASS application backup SHA-256 and recovery pack')
  const begin=performance.now();await stop(a);await assert.rejects(fetch(ca+'/readyz'))
  const continuity=async()=>{for(const m of mdms){const state=assertObject((await call(m.base,'/v1/license',200,undefined,m.cookie)).body,'MDM GET /v1/license');assert.equal(state.state,'valid');const devBody=assertObject((await call(m.base,'/v1/devices',200,undefined,m.cookie)).body,'MDM GET /v1/devices');assertArray(devBody.devices,'MDM GET /v1/devices.devices')}}
  await continuity();console.log('PASS both installations serve devices while A is down')
  execFileSync(path.join(process.env.SystemRoot,'System32','tar.exe'),['-xf',zip,'-C',root]);assert.ok(!fs.existsSync(path.join(root,'license-server.conf')))
  const restored=path.join(root,'restored.conf')
  cli({...be,CENDORYX_BACKUP_PASSPHRASE:recovery},['decrypt-bootstrap',path.join(root,'license-server.conf.enc'),restored])
  pgTool('pg_restore',['--exit-on-error','-d',pg('b'),path.join(root,'db.dump')])
  const backupConf=fs.readFileSync(restored,'utf8');assert.ok(backupConf.includes(`MASTER_KEY=${centralKey}`))
  fs.writeFileSync(restored,backupConf.replaceAll('t17_a','t17_b').replaceAll('17831','17832').replace(ae.CENDORYX_CENTRAL_DATA_DIR,be.CENDORYX_CENTRAL_DATA_DIR))
  const b=start('T17_CENTRAL',be,['-config',restored]);await ready(cb)
  const bc=await signIn(cb,secret);assert.equal((await keys(cb,bc))[0].public_key,key.public_key)
  console.log(`PASS B ready with same authority and operator; elapsed ${((performance.now()-begin)/1000).toFixed(2)} s`)
  for(const m of mdms){
    const view=assertObject((await call(cb,`/v1/installations/${m.id}/packages`,200,undefined,bc)).body, 'GET /v1/installations/{id}/packages')
    const base=assertArray(view.packages,'packages').find(p=>p.kind==='base'&&!p.ended_at)
    assert.ok(base,'restored server has no active base package')
    const issued=assertObject((await call(cb,`/v1/installations/${m.id}/licenses`,201,{action:'renew',package_id:base.package_id||base.id,seats:80,add_months:2,password:pass,totp_code:await nextOtp(secret)},bc)).body, 'POST /v1/installations/{id}/licenses')
    assert.ok(issued.sequence>0,'POST /v1/installations/{id}/licenses.sequence')
    await call(m.base,'/v1/instance/license',204,{action:'switch',url:cb},m.cookie)
    const state=assertObject((await call(m.base,'/v1/license',200,undefined,m.cookie)).body, 'MDM GET /v1/license')
    assert.equal(state.seats,80);assert.equal(state.server_url,cb);assertNonEmptyString(state.last_check_in,'MDM GET /v1/license.last_check_in')
  }
  console.log(`PASS both renewed via B; service recovery elapsed ${((performance.now()-begin)/1000).toFixed(2)} s`)
  const cs=bootstrap(ce);cli({...ce,CENDORYX_RECOVERY_PASSPHRASE:recovery},['restore-recovery-pack','--file',packPath]);const c=start('T17_CENTRAL',ce);await ready(cc)
  const ck=await signIn(cc,cs);assert.equal((await keys(cc,ck))[0].public_key,key.public_key)
  const emergency=assertObject((await call(cc,'/v1/customers',201,{name:'Offline DR test'},ck)).body, 'POST /v1/customers')
  assertNonEmptyString(emergency.id, 'POST /v1/customers.id')
  // The MDM has no internet: its License Server is gone and it never contacts C, only files travel.
  await stop(b);await assert.rejects(fetch(cb+'/readyz'))
  const [m,other]=mdms
  const request=assertObject((await call(m.base,'/v1/instance/license/request',200,undefined,m.cookie)).body, 'MDM GET /v1/instance/license/request')
  assert.equal(request.instance_id, m.id, 'MDM GET /v1/instance/license/request.instance_id')
  const signedBody=assertObject((await call(cc,'/v1/offline/sign',201,{customer_id:emergency.id,edition:'enterprise',term:'monthly',seats:90,months:3,request,password:pass,totp_code:await nextOtp(cs)},ck)).body, 'POST /v1/offline/sign')
  const signed=assertObject(signedBody.license, 'POST /v1/offline/sign.license')
  const mismatch=await call(other.base,'/v1/instance/license',422,{action:'import',file:signed},other.cookie)
  assertObject(mismatch.body, 'MDM POST /v1/instance/license 422')
  assert.equal(mismatch.body.status, 'license_error', 'MDM POST /v1/instance/license 422 status')
  await call(m.base,'/v1/instance/license',204,{action:'import',file:signed,confirm_offline:true},m.cookie)
  const importedState=assertObject((await call(m.base,'/v1/license',200,undefined,m.cookie)).body, 'MDM GET /v1/license')
  assert.equal(importedState.seats,90)
  assert.equal(signed.set?.format_version,3,'an MDM holding a v3 license must get a v3 file')
  assert.equal(importedState.state,'valid')
  assert.equal(importedState.server_url??'','')
  console.log('PASS recovered pack signs emergency file accepted only by the intended installation')

  // Type E: Restore A's db.dump under C's new master key via restore-recovery-pack --reset-unreadable-secrets.
  await stop(c)
  pgTool('pg_restore',['--clean','--if-exists','--exit-on-error','-d',pg('c'),path.join(root,'db.dump')])
  assert.throws(
    ()=>cli({...ce,CENDORYX_RECOVERY_PASSPHRASE:recovery},['restore-recovery-pack','--file',packPath]),
    err => {
      const msg = `${err?.stderr || ''}\n${err?.message || ''}`
      assert.match(msg, /--reset-unreadable-secrets/, `expected --reset-unreadable-secrets refusal, got: ${msg}`)
      assert.ok(!msg.includes(recovery) && !msg.includes(centralKey), 'CLI error output must not leak secrets')
      return true
    }
  )
  const resetOut=cli({...ce,CENDORYX_RECOVERY_PASSPHRASE:recovery},['restore-recovery-pack','--file',packPath,'--reset-unreadable-secrets'])
  assert.match(resetOut,/Restored 1 authority keys/)
  assert.ok(!resetOut.includes(recovery)&&!resetOut.includes(centralKey))
  const c2=start('T17_CENTRAL',ce);await ready(cc)
  const partial=await call(cc,'/v1/auth/login',200,{email:'dr@example.invalid',password:pass})
  assertObject(partial.body, 'POST /v1/auth/login partial')
  assert.equal(partial.body.totp_enrollment_required,true,'POST /v1/auth/login.totp_enrollment_required')
  assertObject(partial.body.operator, 'POST /v1/auth/login.operator')
  assertNonEmptyString(partial.body.operator.id, 'POST /v1/auth/login.operator.id')
  assertNonEmptyString(partial.cookie, 'POST /v1/auth/login partial Set-Cookie')
  const blocked=await call(cc,'/v1/customers',403,undefined,partial.cookie)
  assertObject(blocked.body, 'GET /v1/customers 403')
  assert.equal(blocked.body.status, 'totp_enrollment_required', 'GET /v1/customers 403 status')
  const totpSetup=assertObject((await call(cc,`/v1/operators/${partial.body.operator.id}/2fa/setup`,200,{},partial.cookie)).body, 'POST /v1/operators/{id}/2fa/setup')
  assertNonEmptyString(totpSetup.totp_secret, 'POST /v1/operators/{id}/2fa/setup.totp_secret')
  assertNonEmptyString(totpSetup.otpauth_uri, 'POST /v1/operators/{id}/2fa/setup.otpauth_uri')
  const enableBody=assertObject((await call(cc,`/v1/operators/${partial.body.operator.id}/2fa/enable`,200,{password:pass,totp_secret:totpSetup.totp_secret,totp_code:await nextOtp(totpSetup.totp_secret)},partial.cookie)).body, 'POST /v1/operators/{id}/2fa/enable')
  assertObject(enableBody.operator, 'POST /v1/operators/{id}/2fa/enable.operator')
  assert.equal(enableBody.operator.totp_enabled, true, 'POST /v1/operators/{id}/2fa/enable.operator.totp_enabled')
  const ck2=await signIn(cc,totpSetup.totp_secret)
  assert.equal((await keys(cc,ck2))[0].public_key,key.public_key)
  const instsBody=assertObject((await call(cc,'/v1/installations',200,undefined,ck2)).body, 'GET /v1/installations')
  const insts=assertArray(instsBody.installations, 'GET /v1/installations.installations')
  assert.equal(insts.length,2)
  for (const inst of insts) {
    assertObject(inst, 'GET /v1/installations item')
    assertObject(inst.latest_license, 'GET /v1/installations item.latest_license')
    assert.equal(inst.latest_license.key_id,key.key_id)
  }
  const settings=assertObject((await call(cc,'/v1/settings',200,undefined,ck2)).body, 'GET /v1/settings')
  assert.equal('settings' in settings,false,'GET /v1/settings must return top-level fields without .settings wrapper')
  assertBoolean(settings.backup_passphrase_set,'GET /v1/settings.backup_passphrase_set')
  assertBoolean(settings.smtp_password_set,'GET /v1/settings.smtp_password_set')
  assertBoolean(settings.telegram_bot_token_set,'GET /v1/settings.telegram_bot_token_set')
  assert.equal(settings.backup_passphrase_set,false)
  assert.equal(settings.smtp_password_set,false)
  assert.equal(settings.telegram_bot_token_set,false)
  const auditBody=assertObject((await call(cc,'/v1/audit',200,undefined,ck2)).body, 'GET /v1/audit')
  const auditEntries=assertArray(auditBody.entries, 'GET /v1/audit.entries')
  assert.ok(auditEntries.some(e=>e.action==='operator.2fa_reset'))
  assert.ok(auditEntries.some(e=>e.action==='authority_key.recovery_pack_restored'))
  console.log('PASS Type E recovery under new master key preserves issued history and resets unreadable secrets')
}
main().catch(e=>{console.error(e.message);process.exitCode=1}).finally(async()=>{for(const p of processes.reverse())await stop(p);if(!process.exitCode)fs.rmSync(root,{recursive:true,force:true});else console.error('Local diagnostic logs:',root)})
