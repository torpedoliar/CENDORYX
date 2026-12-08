// Local Windows lab only. Use fresh, migrated/seeded DBs and temporary binaries.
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
async function call(base,route,status,data,cookie,method=data===undefined?'GET':'POST') {
  const r=await fetch(base+route,{method,headers:{'content-type':'application/json',...(cookie?{cookie}:{})},body:data===undefined?undefined:JSON.stringify(data),signal:AbortSignal.timeout(30000)})
  const text=await r.text();assert.equal(r.status,status,`${method} ${route}: ${r.status===status?'':text}`)
  return {body:text?JSON.parse(text):null,cookie:r.headers.get('set-cookie')?.split(';')[0]}
}
function otp(secret, step = Math.floor(Date.now()/30000)) {
  const bits=[...secret.replace(/=+$/,'')].map(c=>'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5,'0')).join('')
  const ctr=Buffer.alloc(8);ctr.writeBigUInt64BE(BigInt(step))
  const h=createHmac('sha1',Buffer.from(bits.match(/.{8}/g).map(b=>parseInt(b,2)))).update(ctr).digest()
  return String((h.readUInt32BE(h[19]&15)&0x7fffffff)%1000000).padStart(6,'0')
}
const usedTotpSteps = new Map()
function nextOtp(secret) {
  const nowStep = Math.floor(Date.now()/30000)
  const prev = usedTotpSteps.get(secret)
  const step = prev === undefined ? nowStep - 1 : Math.max(prev + 1, nowStep)
  usedTotpSteps.set(secret, step)
  return otp(secret, step)
}
function bootstrap(env) {return cli(env,['bootstrap-operator','--email','dr@example.invalid','--password',pass]).match(/TOTP_SECRET=(\S+)/)[1]}
async function signIn(base,secret) {return (await call(base,'/v1/auth/login',200,{email:'dr@example.invalid',password:pass,totp_code:nextOtp(secret)})).cookie}
async function main() {
  if (Date.now() % 30000 > 24000) await new Promise(r => setTimeout(r, 30050 - (Date.now() % 30000)))
  const ae=centralEnv('a',17831), be=centralEnv('b',17832), ce=centralEnv('c',17833,Buffer.alloc(32,18).toString('base64'))
  const secret=bootstrap(ae), conf=path.join(root,'a.conf')
  fs.writeFileSync(conf,Object.entries(ae).map(([k,v])=>`${k}=${v}\n`).join(''))
  const a=start('T17_CENTRAL',ae,['-config',conf]);await ready(ca)
  const ac=await signIn(ca,secret)
  const keys=async (base,cookie)=>(await call(base,'/v1/authority-keys',200,undefined,cookie)).body.keys
  const [key]=await keys(ca,ac)
  const customer=(await call(ca,'/v1/customers',201,{name:'DR test'},ac)).body
  const mdms=[]
  for (const [i,label] of ['one','two'].entries()) {
    const port=17834+i, base=`http://127.0.0.1:${port}`
    start('T17_MDM',{CENDORYX_DATABASE_URL:db(`${prefix}_${label}`,'cendoryx_app'),CENDORYX_AUTH_ENABLED:'1',CENDORYX_LISTEN_ADDR:`127.0.0.1:${port}`,CENDORYX_LICENSE_PUBLIC_KEY:`${key.key_id}:${key.public_key}`,CENDORYX_MASTER_KEY:Buffer.alloc(32,40+i).toString('base64')})
    await ready(base)
    const cookie=(await call(base,'/v1/auth/login',200,{email:'owner@sinarlogam.example',password:'dev-password-change-me'})).cookie
    const code=(await call(ca,'/v1/activation-codes',201,{customer_id:customer.id,edition:'enterprise',term:'monthly',seats:50,duration_months:1,valid_hours:24},ac)).body.code
    await call(base,'/v1/instance/license',204,{action:'activate',url:ca,code},cookie)
    const state=(await call(base,'/v1/license',200,undefined,cookie)).body
    assert.equal(state.seats,50);mdms.push({base,cookie,id:state.instance_id})
  }
  assert.notEqual(mdms[0].id,mdms[1].id);console.log('PASS two independently activated installations')
  const backups=path.join(root,'backups')
  await call(ca,'/v1/settings',200,{backup_dir:backups,backup_passphrase:recovery},ac,'PUT')
  const pack=(await call(ca,'/v1/recovery-pack',200,{passphrase:recovery,password:pass,totp_code:nextOtp(secret)},ac)).body.recovery_pack
  const packPath=path.join(root,'recovery.json');fs.writeFileSync(packPath,JSON.stringify(pack))
  const backup=(await call(ca,'/v1/backups/run',201,{},ac)).body
  const zip=path.join(backups,backup.file_name)
  assert.equal(backup.status,'succeeded');assert.equal(require('node:crypto').createHash('sha256').update(fs.readFileSync(zip)).digest('hex'),backup.sha256)
  console.log('PASS application backup SHA-256 and recovery pack')
  const begin=performance.now();await stop(a);await assert.rejects(fetch(ca+'/readyz'))
  const continuity=async()=>{for(const m of mdms){const state=(await call(m.base,'/v1/license',200,undefined,m.cookie)).body;assert.equal(state.state,'valid');await call(m.base,'/v1/devices',200,undefined,m.cookie)}}
  await continuity();console.log('PASS both installations serve devices while A is down')
  execFileSync(path.join(process.env.SystemRoot,'System32','tar.exe'),['-xf',zip,'-C',root]);assert.ok(!fs.existsSync(path.join(root,'license-server.conf')))
  const restored=path.join(root,'restored.conf')
  cli({...be,CENDORYX_BACKUP_PASSPHRASE:recovery},['decrypt-bootstrap',path.join(root,'license-server.conf.enc'),restored])
  pgTool('pg_restore',['--exit-on-error','-d',pg('b'),path.join(root,'db.dump')])
  const backupConf=fs.readFileSync(restored,'utf8');assert.ok(backupConf.includes(`MASTER_KEY=${centralKey}`))
  fs.writeFileSync(restored,backupConf.replaceAll('t17_a','t17_b').replaceAll('17831','17832').replace(ae.CENDORYX_CENTRAL_DATA_DIR,be.CENDORYX_CENTRAL_DATA_DIR))
  start('T17_CENTRAL',be,['-config',restored]);await ready(cb)
  const bc=await signIn(cb,secret);assert.equal((await keys(cb,bc))[0].public_key,key.public_key)
  console.log(`PASS B ready with same authority and operator; elapsed ${((performance.now()-begin)/1000).toFixed(2)} s`)
  for(const m of mdms){
    await call(cb,`/v1/installations/${m.id}/licenses`,201,{edition:'enterprise',term:'monthly',seats:80,months:2},bc)
    await call(m.base,'/v1/instance/license',204,{action:'switch',url:cb},m.cookie)
    const state=(await call(m.base,'/v1/license',200,undefined,m.cookie)).body
    assert.equal(state.seats,80);assert.equal(state.server_url,cb);assert.ok(state.last_check_in)
  }
  console.log(`PASS both renewed via B; service recovery elapsed ${((performance.now()-begin)/1000).toFixed(2)} s`)
  const cs=bootstrap(ce);cli({...ce,CENDORYX_RECOVERY_PASSPHRASE:recovery},['restore-recovery-pack','--file',packPath]);const c=start('T17_CENTRAL',ce);await ready(cc)
  const ck=await signIn(cc,cs);assert.equal((await keys(cc,ck))[0].public_key,key.public_key)
  const emergency=(await call(cc,'/v1/customers',201,{name:'Offline DR test'},ck)).body
  const [m,other]=mdms
  const request=(await call(m.base,'/v1/instance/license/request',200,undefined,m.cookie)).body
  const signed=(await call(cc,'/v1/offline/sign',201,{customer_id:emergency.id,edition:'enterprise',term:'monthly',seats:90,months:3,request},ck)).body.license
  await call(other.base,'/v1/instance/license',422,{action:'import',file:signed},other.cookie)
  await call(m.base,'/v1/instance/license',204,{action:'import',file:signed},m.cookie)
  assert.equal((await call(m.base,'/v1/license',200,undefined,m.cookie)).body.seats,90)
  console.log('PASS recovered pack signs emergency file accepted only by the intended installation')

  // Type E: Restore A's db.dump under C's new master key via restore-recovery-pack --reset-unreadable-secrets.
  await stop(c)
  pgTool('pg_restore',['--clean','--if-exists','--exit-on-error','-d',pg('c'),path.join(root,'db.dump')])
  assert.throws(()=>cli({...ce,CENDORYX_RECOVERY_PASSPHRASE:recovery},['restore-recovery-pack','--file',packPath]))
  const resetOut=cli({...ce,CENDORYX_RECOVERY_PASSPHRASE:recovery},['restore-recovery-pack','--file',packPath,'--reset-unreadable-secrets'])
  assert.match(resetOut,/Restored 1 authority keys/)
  assert.ok(!resetOut.includes(recovery)&&!resetOut.includes(centralKey))
  const c2=start('T17_CENTRAL',ce);await ready(cc)
  const partial=await call(cc,'/v1/auth/login',200,{email:'dr@example.invalid',password:pass})
  assert.equal(partial.body.totp_enrollment_required,true)
  await call(cc,'/v1/customers',403,undefined,partial.cookie)
  const totpSetup=(await call(cc,`/v1/operators/${partial.body.operator.id}/2fa/setup`,200,{},partial.cookie)).body
  await call(cc,`/v1/operators/${partial.body.operator.id}/2fa/enable`,200,{password:pass,totp_secret:totpSetup.totp_secret,totp_code:nextOtp(totpSetup.totp_secret)},partial.cookie)
  const ck2=await signIn(cc,totpSetup.totp_secret)
  assert.equal((await keys(cc,ck2))[0].public_key,key.public_key)
  const insts=(await call(cc,'/v1/installations',200,undefined,ck2)).body.installations
  assert.equal(insts.length,2)
  for (const inst of insts) { assert.equal(inst.latest_license.key_id,key.key_id) }
  const settings=(await call(cc,'/v1/settings',200,undefined,ck2)).body.settings
  assert.equal(settings.backup_passphrase_set,false)
  const auditEntries=(await call(cc,'/v1/audit',200,undefined,ck2)).body.entries
  assert.ok(auditEntries.some(e=>e.action==='operator.2fa_reset'))
  assert.ok(auditEntries.some(e=>e.action==='authority_key.recovery_pack_restored'))
  console.log('PASS Type E recovery under new master key preserves issued history and resets unreadable secrets')
}
main().catch(e=>{console.error(e.message);process.exitCode=1}).finally(async()=>{for(const p of processes.reverse())await stop(p);if(!process.exitCode)fs.rmSync(root,{recursive:true,force:true});else console.error('Local diagnostic logs:',root)})
