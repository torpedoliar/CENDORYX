package id.cendoryx.agent.sync

import android.Manifest
import android.annotation.SuppressLint
import android.app.admin.DevicePolicyManager
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.PackageManager
import android.os.BatteryManager
import android.os.Build
import android.os.StatFs
import android.util.Log
import java.io.File
import id.cendoryx.agent.BuildConfig
import id.cendoryx.agent.admin.CendoryxAdminReceiver
import id.cendoryx.agent.core.AckLedger
import id.cendoryx.agent.core.AckOutcome
import id.cendoryx.agent.core.AgentResponse
import id.cendoryx.agent.core.AgentSession
import id.cendoryx.agent.core.AgentWire.AgentUpdate
import id.cendoryx.agent.core.BackoffPolicy
import id.cendoryx.agent.core.CommandAction
import id.cendoryx.agent.core.ExecutionResult
import id.cendoryx.agent.core.Json
import id.cendoryx.agent.core.JsonException
import id.cendoryx.agent.core.LocationRule
import id.cendoryx.agent.core.PolicyApplyResult
import id.cendoryx.agent.core.PolicyRules
import id.cendoryx.agent.core.PublishedAgentPolicy
import id.cendoryx.agent.core.CredentialRenewal
import id.cendoryx.agent.core.DeviceFacts
import id.cendoryx.agent.core.EnrollOutcome
import id.cendoryx.agent.core.EnrollReport
import id.cendoryx.agent.core.HeartbeatFacts
import id.cendoryx.agent.core.InventoryReport
import id.cendoryx.agent.core.NetworkInventory
import id.cendoryx.agent.core.HttpAgentApi
import id.cendoryx.agent.core.KeyAliases
import id.cendoryx.agent.core.PinnedTrust
import id.cendoryx.agent.core.Pkcs10
import id.cendoryx.agent.core.Retrier
import id.cendoryx.agent.core.RuleApplyState
import id.cendoryx.agent.core.RuleOutcome
import id.cendoryx.agent.core.ShiftEvents
import id.cendoryx.agent.core.ApkDownloader
import id.cendoryx.agent.core.BackgroundCommandLane
import id.cendoryx.agent.core.SyncEngine
import id.cendoryx.agent.core.SyncOutcome
import id.cendoryx.agent.core.SyncReport
import id.cendoryx.agent.core.UrlConnectionTransport
import id.cendoryx.agent.core.WipeIntentState
import id.cendoryx.agent.core.AgentPhase
import id.cendoryx.agent.core.DoorbellLoop
import id.cendoryx.agent.core.DoorbellWake
import id.cendoryx.agent.core.EventOutbox
import id.cendoryx.agent.service.HeartbeatService
import id.cendoryx.agent.store.AgentStore
import id.cendoryx.agent.work.AgentScheduler
import id.cendoryx.agent.store.KeystoreOutboxCipher

/**
 * Android glue for one sync pass: reads the persisted state, builds the HTTP client, runs
 * enrollment (only while a token is still held), then heartbeat + command loop, and writes
 * the bookkeeping back. All decisions live in [SyncEngine]; this file only touches Android.
 */
object AgentSync {
    private const val TAG = "CendoryxSync"
    // Just past server's 1-minute wipeContactMargin so web flips "Diterima HP" -> Gagal promptly (7-40).
    internal const val WIPE_REJECTED_HEARTBEAT_DELAY_MS = 65_000L

    @Volatile private var commandLane: BackgroundCommandLane? = null
    private val selfUpdateInFlight = java.util.concurrent.atomic.AtomicBoolean(false)
    private val prereqInFlight = java.util.concurrent.atomic.AtomicBoolean(false)

    private fun backgroundLane(context: Context): BackgroundCommandLane {
        commandLane?.let { return it }
        return synchronized(this) {
            commandLane ?: newBackgroundLane(context.applicationContext).also { commandLane = it }
        }
    }

    internal fun newBackgroundLane(
        appContext: Context,
        executor: java.util.concurrent.ExecutorService = java.util.concurrent.Executors.newSingleThreadExecutor { r ->
            Thread(r, "cendoryx-download").apply { isDaemon = true }
        },
    ): BackgroundCommandLane = BackgroundCommandLane(
        executor = executor,
        onCompleted = { AgentScheduler.syncNow(appContext) },
        // The sync pass's wake lock is gone once it returns; a screen-off download needs its own.
        around = { task -> runWithWakeLock(appContext, DOWNLOAD_WAKELOCK_TAG, DOWNLOAD_WAKELOCK_TIMEOUT_MS, task) },
        onError = { e -> Log.w(TAG, "background task failed: " + e.javaClass.simpleName) },
    )

    private var processLedger: AckLedger? = null

    /** One ledger per process: a second instance would save over the lane's markers. */
    @Synchronized
    internal fun sharedLedger(store: AgentStore): AckLedger =
        processLedger ?: store.ackLedger().also { processLedger = it }

    enum class RunKind { OK, NO_CONFIG, NO_CREDENTIAL, RETRY_LATER, REENROLL_REQUIRED, PERMANENT_FAILURE }

    data class RunReport(
        val kind: RunKind,
        val detail: String? = null,
        val sync: SyncReport? = null,
        val enroll: EnrollReport? = null,
    )

    /**
     * Serialised on the object: a provisioning broadcast can schedule more than one
     * WorkManager pass in the same process, and two passes enrolling at once would rotate
     * each other's credential (the last write wins, the first credential is revoked). One
     * pass at a time makes "enroll then discard the spent token" atomic enough in practice.
     */
    @Synchronized
    fun runOnce(context: Context): RunReport {
        // This pass fulfils every wake requested before it started; only a wake that arrives
        // while it runs may cut its doorbell hold short.
        DoorbellWake.consume()
        val store = AgentStore(context)
        val serverUrl = store.serverUrl() ?: return RunReport(RunKind.NO_CONFIG, store.configError())
        var transport = transportFor(store, serverUrl)
            ?: return RunReport(RunKind.NO_CONFIG, "https server without pinned Cendoryx CA anchors")
        var api = HttpAgentApi(transport, serverUrl, BuildConfig.VERSION_NAME)
        val ledger: AckLedger = sharedLedger(store)
        val session = AgentSession(store.state()) { store.saveState(it) }
        val admin = CendoryxAdminReceiver.component(context)

        // The outbox is created before the engine so a finished policy apply can queue its
        // event synchronously (agent-v1 §8); the same store survives process death.
        val outbox = outbox(context)
        // install_app downloads through the same credential and pinned transport as every
        // other agent call; the downloader verifies the catalog SHA-256 before installing.
        val apkDownloader = ApkDownloader { action, dest ->
            val secret = session.state.credential?.secret
                ?: return@ApkDownloader AgentResponse.Rejected(0, "no credential")
            apiDownload(context, api, secret, action, dest)
        }
        val policyApplier = AndroidPolicyApplier(context, admin, store)
        val executor = AndroidCommandExecutor(
            context = context,
            store = store,
            apkDownloader = apkDownloader,
            resumeKiosk = {
                val outcome = policyApplier.resumeKioskFromCommand()
                if (outcome.state == RuleApplyState.APPLIED) {
                    runCatching {
                        outbox.append("agent_lifecycle", mapOf("event" to "kiosk_resumed"), System.currentTimeMillis())
                    }
                    AgentScheduler.syncNow(context.applicationContext)
                    ExecutionResult.Succeeded
                } else {
                    ExecutionResult.Failed(outcome.reason ?: "kiosk resume failed")
                }
            },
        )
        val lane = backgroundLane(context)
        val appContext = context.applicationContext
        fun buildEngine(client: HttpAgentApi): SyncEngine = SyncEngine(
            api = client,
            executor = executor,
            ledger = ledger,
            session = session,
            retrier = Retrier(BackoffPolicy(baseMs = 2_000, maxMs = 60_000, maxAttempts = 4)),
            retainPolicy = { policy -> synchronized(AndroidPolicyApplier.policyLock) { store.savePolicy(policy) } },
            policyApplier = policyApplier,
            persistApplyState = { result ->
                synchronized(AndroidPolicyApplier.policyLock) {
                    val ok = store.savePolicyApply(result)
                    if (ok && result.allTerminal) {
                        outbox.append("policy_applied", mapOf("version" to result.version, "state" to result.level()), System.currentTimeMillis())
                    }
                    ok
                }
            },
            onLedgerChanged = { store.saveAckLedger(ledger) },
            // Wipe (ADR 0053): PENDING_ACK -> ACK_ATTEMPTED -> ACK_CONFIRMED via commit().
            wipeIntentStore = store.wipeIntentStore(),
            selfPackageName = context.packageName,
            installedVersionCode = { BuildConfig.VERSION_CODE.toLong() },
            commandLane = lane,
            // The heartbeat names the device's custody mode (ADR 0009): the status screen
            // offers named Check In only on shared_login groups.
            onHeartbeat = { reply ->
                store.saveDeviceMode(reply.deviceMode)
                reply.agentUpdate?.let { update ->
                    val now = System.currentTimeMillis()
                    if (update.versionCode > BuildConfig.VERSION_CODE.toLong() &&
                        store.selfUpdateDue(update.versionCode, now) &&
                        selfUpdateInFlight.compareAndSet(false, true)
                    ) {
                        val submitted = lane.submitMaintenance {
                            try {
                                selfUpdateIfDue(appContext, AgentStore(appContext), executor, apkDownloader, update)
                            } finally {
                                selfUpdateInFlight.set(false)
                            }
                        }
                        if (!submitted) selfUpdateInFlight.set(false)
                    }
                }
            },
        )

        var engine = buildEngine(api)

        // Crash window from an earlier pass: ONLY an ACK_CONFIRMED intent may trigger a reset
        // without first confirming with the server. PENDING_ACK and ACK_ATTEMPTED stay queued
        // for SyncEngine.sync to confirm via api.ack before any wipe can execute.
        store.pendingWipe()?.let { intent ->
            val state = session.state
            val sameDevice = state.phase == AgentPhase.ENROLLED && state.credential?.deviceId == intent.deviceId
            val nowMs = System.currentTimeMillis()
            val age = nowMs - intent.acceptedAt
            when {
                !sameDevice || age > SyncEngine.WIPE_INTENT_TTL_MS || nowMs >= intent.expiresAt ->
                    Log.i("CendoryxWipe", "pending wipe intent discarded: enrollment changed or window closed").also { store.clearPendingWipe() }
                age > SyncEngine.WIPE_INTENT_MAX_DELAY_MS ->
                    Log.w("CendoryxWipe", "pending wipe expired before it could run; the device is no longer reset automatically").also { store.clearPendingWipe() }
                intent.state == WipeIntentState.REPORT_FAILED ->
                    Log.w("CendoryxWipe", "pending wipe failure awaiting server report")
                intent.state != WipeIntentState.ACK_CONFIRMED ->
                    Log.i("CendoryxWipe", "pending wipe awaiting server ack confirmation (state=" + intent.state + ")")
                executor.wipeBlockedReason() != null -> Unit // keep ACK_CONFIRMED; a later pass may be allowed
                SyncEngine.isWipeIntentExpired(intent, System.currentTimeMillis()) ->
                    Log.w("CendoryxWipe", "pending wipe expired before it could run; the device is no longer reset automatically").also { store.clearPendingWipe() }
                else -> {
                    Log.w("CendoryxWipe", "resuming an accepted wipe that never ran")
                    when (val wipeResult = executor.execute(CommandAction.Wipe)) {
                        is ExecutionResult.Succeeded -> store.clearPendingWipe()
                        is ExecutionResult.Failed ->
                            store.savePendingWipe(intent.copy(state = WipeIntentState.REPORT_FAILED, failureReason = wipeResult.reason))
                    }
                }
            }
        }

        var enrollReport: EnrollReport? = null
        val token = store.enrollmentToken()
        if (token != null && session.canSync(System.currentTimeMillis())) {
            // Crash window: a successful enroll may have left the spent token on disk.
            store.clearEnrollmentToken()
        } else if (token != null) {
            // Ask for the attestation nonce before the key exists (ADR 0032 §2); a server
            // without attestation roots answers attestation_required=false and the agent
            // enrolls without a challenge, exactly as before.
            var enrollmentNonce: String? = null
            var challenge: ByteArray? = null
            var enrollmentAlias = store.deviceKeyAlias()
            when (val begin = api.beginEnrollment(token)) {
                is AgentResponse.Success -> if (begin.value.attestationRequired) {
                    enrollmentNonce = begin.value.nonce
                    challenge = begin.value.nonce.toByteArray(Charsets.UTF_8)
                    // The nonce is baked into the key at generation time, so an existing key
                    // can never satisfy a fresh challenge. Generate the attested key under the
                    // spare alias: a working certificate keeps its key until enrollment
                    // succeeds, and a failed attempt is discarded afterwards.
                    enrollmentAlias = KeyAliases.next(store.deviceKeyAlias())
                    DeviceKeyStore.deleteKey(enrollmentAlias)
                }
                is AgentResponse.Unauthorized -> {
                    session.onUnauthorized("enrollment begin refused (HTTP " + begin.status + ")")
                    return RunReport(RunKind.REENROLL_REQUIRED, "credential rejected")
                }
                else -> Unit // no nonce: enroll without attestation
            }
            enrollReport = engine.enroll(token, deviceFacts(context, store, enrollmentNonce, challenge, enrollmentAlias))
            if (enrollReport.outcome == EnrollOutcome.ENROLLED) {
                // Events queued before this enrollment belonged to the previous identity
                // (a different device id after a re-enroll); they must not replay into the
                // new one — a stale shift_login would open a custody session for the wrong
                // handset. The queue starts clean under the new identity.
                outbox.clear()
                store.clearEnrollmentToken()
                // The server may have issued a client certificate in the same response;
                // persist it for later passes and install it into the Keystore (ADR 0032 §3).
                store.saveDeviceCertificate(enrollReport.clientCertificate, enrollReport.certificateExpiresAtEpochMs)
                var installed = false
                enrollReport.clientCertificate?.let { cert ->
                    try {
                        DeviceKeyStore.installClientCertificate(cert, enrollmentAlias)
                        if (enrollmentAlias != store.deviceKeyAlias()) {
                            // Attested enrollment succeeded: the fresh key becomes the
                            // identity and the key it replaced can be discarded.
                            store.setDeviceKeyAlias(enrollmentAlias)
                            DeviceKeyStore.deleteKey(KeyAliases.next(enrollmentAlias))
                        }
                        installed = true
                    } catch (e: Exception) {
                        Log.w(TAG, "failed to install the client certificate: " + e.javaClass.simpleName)
                    }
                }
                // Rebuild the transport so the REST OF THIS PASS presents the certificate.
                // The bearer was just revoked by the issuance, so continuing with the old
                // transport would 401 and strand the device on REENROLL_REQUIRED.
                if (installed) {
                    transportFor(store, serverUrl)?.let { rebuilt ->
                        transport = rebuilt
                        api = HttpAgentApi(transport, serverUrl, BuildConfig.VERSION_NAME)
                        engine = buildEngine(api)
                    }
                }
                outbox.append("agent_lifecycle", mapOf("event" to "enrolled"), System.currentTimeMillis())
        Log.i(TAG, "device enrolled; enrollment token discarded")
            } else if (enrollmentAlias != store.deviceKeyAlias()) {
                // The attested attempt failed; leave no half-generated key behind. The active
                // identity (if any) was never touched.
                DeviceKeyStore.deleteKey(enrollmentAlias)
            }
        }

        // Renew the client certificate as it approaches expiry (2/3 of a 30-day life).
        // A failed renewal is not fatal: the current certificate still authenticates until
        // its own notAfter, and the next pass tries again. The debug receiver can force a
        // rekey on demand to prove the rotation path on a real device.
        val current = store.state().credential
        if (current != null && store.clientCertificate() != null &&
            (store.consumeForcedRenewal() || CredentialRenewal.needsRenewal(store.clientCertificateExpiresAtEpochMs(), System.currentTimeMillis()))
        ) {
            // Rekey (ADR 0032 §3): build the next key under the SPARE alias first, install
            // the new certificate there, switch the active alias, and only then delete the
            // old key. A failed renewal leaves the working identity untouched. The renewed
            // key is ATTESTED like the enrolled one: the server issues a device nonce, the
            // spare key is generated with it as the challenge, and chain + nonce travel
            // with the CSR. A refused attestation leaves the old certificate live.
            val activeAlias = store.deviceKeyAlias()
            val nextAlias = KeyAliases.next(activeAlias)
            try {
                DeviceKeyStore.deleteKey(nextAlias)
                var renewalNonce: String? = null
                var challenge: ByteArray? = null
                when (val begin = api.beginRenewal(current.secret)) {
                    is AgentResponse.Success -> if (begin.value.attestationRequired && begin.value.nonce != null) {
                        renewalNonce = begin.value.nonce
                        challenge = begin.value.nonce.toByteArray(Charsets.UTF_8)
                    }
                    // A refused/unavailable begin is not fatal: renew unattested, the
                    // server records whatever it can verify (ADR 0032 §1).
                    else -> Log.i(TAG, "renewal begin without attestation; rekeying unattested")
                }
                val (pub, priv) = DeviceKeyStore.ensureKey(challenge, nextAlias)
                val csr = android.util.Base64.encodeToString(Pkcs10.build("cendoryx-device", pub, priv), android.util.Base64.NO_WRAP)
                val chain = if (challenge != null) DeviceKeyStore.attestationChainPEM(nextAlias) else null
                when (val renewal = api.renew(current.secret, csr, renewalNonce, chain)) {
                    is AgentResponse.Success -> {
                        store.saveDeviceCertificate(renewal.value.certificatePEM, renewal.value.expiresAtEpochMs)
                        DeviceKeyStore.installClientCertificate(renewal.value.certificatePEM, nextAlias)
                        store.setDeviceKeyAlias(nextAlias)
                        DeviceKeyStore.deleteKey(activeAlias)
                        transportFor(store, serverUrl)?.let { rebuilt ->
                            transport = rebuilt
                            api = HttpAgentApi(transport, serverUrl, BuildConfig.VERSION_NAME)
                            engine = buildEngine(api)
                        }
                        outbox.append("agent_lifecycle", mapOf("event" to "rekeyed"), System.currentTimeMillis())
                        Log.i(TAG, "client certificate renewed with a new key")
                    }
                    is AgentResponse.Unauthorized -> session.onUnauthorized("certificate renewal refused (HTTP " + renewal.status + ")")
                    else -> Log.w(TAG, "certificate renewal deferred; the current certificate still works")
                }
            } catch (e: Exception) {
                // Keep the working identity: the spare key is discarded, the active one stays.
                DeviceKeyStore.deleteKey(nextAlias)
                Log.w(TAG, "certificate renewal failed locally: " + e.javaClass.simpleName)
            }
        }

        var sync = engine.sync(heartbeatFacts(context, store.policyVersionSeen()))
        if (sync.wipeRejectedAfterAck) {
            AgentScheduler.scheduleRetryAfter(appContext, WIPE_REJECTED_HEARTBEAT_DELAY_MS, AgentScheduler.WIPE_REPORT_WORK)
        }
        if (sync.outcome == SyncOutcome.SYNCED) {
            armResetPasswordToken(context, store)
        }
        store.saveAckLedger(ledger)
        // Fase C & D: flush outbox, sync inventory, and run Stage 3 prerequisite installs on
        // the background download lane so slow APK transfers never block urgent commands.
        if (sync.outcome == SyncOutcome.SYNCED) {
            flushOutbox(store, api, session, outbox)
            reportInventory(context, api, session, store)
            if (prereqInFlight.compareAndSet(false, true)) {
                val prereqApi = api
                val prereqSession = session
                val submitted = lane.submitMaintenance {
                    try {
                        val prereqStore = AgentStore(appContext)
                        val prereqOutbox = outbox(appContext)
                        val prereqSummary = KioskPrerequisiteInstaller(
                            context = appContext,
                            store = prereqStore,
                            appendOutboxEvent = { kind, payload, at -> prereqOutbox.append(kind, payload, at) },
                            downloader = apkDownloader,
                            installApk = executor::installApk,
                        ).runIfWaiting()
                        if (prereqSummary.shouldConverge) {
                            reportInventory(appContext, prereqApi, prereqSession, prereqStore)
                            val converged = reapplyStoredPolicy(appContext, prereqStore, admin, prereqOutbox)
                            val secret = prereqSession.state.credential?.secret
                            if (converged != null && secret != null) {
                                val confirmFacts = heartbeatFacts(appContext, prereqStore.policyVersionSeen()).copy(
                                    appliedPolicyVersion = converged.takeIf { it.allTerminal }?.version,
                                    policyApplyState = converged.level(),
                                    policyRuleStatus = converged.toWire(),
                                )
                                prereqApi.heartbeat(secret, confirmFacts)
                            }
                            flushOutbox(prereqStore, prereqApi, prereqSession, prereqOutbox)
                            AgentScheduler.syncNow(appContext)
                        } else if (prereqSummary.retryDelayMs != null && prereqSummary.retryDelayMs > 0L) {
                            AgentScheduler.scheduleRetryAfter(appContext, prereqSummary.retryDelayMs)
                        }
                    } finally {
                        prereqInFlight.set(false)
                    }
                }
                if (!submitted) prereqInFlight.set(false)
            }
            store.saveAckLedger(ledger)
        }
        store.saveRun(sync.outcome.name, sync.detail ?: enrollReport?.detail, System.currentTimeMillis())
        if (sync.outcome == SyncOutcome.SYNCED) {
            // Collect location asynchronously off AgentSync's lock and the doorbell loop so
            // slow GPS/provider waits never delay command execution, acks, or the next wake.
            collectLocationIfPolicyAsks(context, store)
        }
        val kind = when (sync.outcome) {
            SyncOutcome.SYNCED -> RunKind.OK
            SyncOutcome.NOT_ENROLLED -> RunKind.NO_CREDENTIAL
            SyncOutcome.REENROLL_REQUIRED -> RunKind.REENROLL_REQUIRED
            SyncOutcome.RETRY_LATER -> RunKind.RETRY_LATER
            SyncOutcome.PERMANENT_FAILURE -> RunKind.PERMANENT_FAILURE
        }
        if (session.state.phase == AgentPhase.ENROLLED &&
            CendoryxAdminReceiver.isDeviceOwner(context) &&
            !HeartbeatService.isRunning
        ) {
            runCatching { HeartbeatService.start(context.applicationContext) }
                .onFailure { Log.w(TAG, "heartbeat service start failed: " + it.javaClass.simpleName) }
        }
        Log.i(TAG, "sync pass: " + sync.outcome.name + " (claimed=" + sync.claimed + ", acked=" + sync.acked + ")" +
            (sync.detail?.let { " detail=" + it } ?: ""))
        return RunReport(kind, sync.detail ?: enrollReport?.detail, sync, enrollReport)
    }

    /** Result of a single doorbell long-poll outside [runOnce]'s lock. */
    internal data class SignalCallResult(
        val outcome: DoorbellLoop.SignalOutcome,
        val reasons: List<String> = emptyList(),
        val cursor: String? = null,
        val elapsedSeconds: Long = 0L,
    )

    internal fun isNetworkConnected(context: Context): Boolean {
        val cm = context.getSystemService(android.net.ConnectivityManager::class.java) ?: return false
        val active = cm.activeNetwork ?: return false
        val caps = cm.getNetworkCapabilities(active) ?: return false
        return caps.hasCapability(android.net.NetworkCapabilities.NET_CAPABILITY_INTERNET)
    }

    /**
     * Performs one doorbell long-poll without holding [runOnce]'s monitor, so local syncs and
     * commands never wait behind an open hold.
     */
    internal fun signalOnce(context: Context, holdSeconds: Int): SignalCallResult {
        val store = AgentStore(context)
        val session = AgentSession(store.state()) { store.saveState(it) }
        if (session.state.phase != AgentPhase.ENROLLED) {
            return SignalCallResult(DoorbellLoop.SignalOutcome.UNAUTHORIZED)
        }
        val credential = session.state.credential?.secret
            ?: return SignalCallResult(DoorbellLoop.SignalOutcome.UNAUTHORIZED)
        val serverUrl = store.serverUrl()
            ?: return SignalCallResult(DoorbellLoop.SignalOutcome.ERROR)
        val transport = transportFor(store, serverUrl)
            ?: return SignalCallResult(DoorbellLoop.SignalOutcome.ERROR)
        val api = HttpAgentApi(transport, serverUrl, BuildConfig.VERSION_NAME)
        if (!isNetworkConnected(context)) {
            return SignalCallResult(DoorbellLoop.SignalOutcome.NETWORK_LOST)
        }
        DoorbellWake.consumeLastHoldWoken()
        val started = android.os.SystemClock.elapsedRealtime()
        val reply = api.signal(credential, store.doorbellCursor(), holdSeconds)
        val elapsed = ((android.os.SystemClock.elapsedRealtime() - started) / 1000L).coerceAtLeast(0L)
        return when (reply) {
            is AgentResponse.Success -> SignalCallResult(
                outcome = DoorbellLoop.SignalOutcome.SUCCESS,
                reasons = reply.value.reasons,
                cursor = reply.value.cursor,
                elapsedSeconds = elapsed,
            )
            is AgentResponse.Unauthorized -> {
                // Do not clear credentials or mark REENROLL_REQUIRED outside runOnce's lock:
                // a concurrent renewal or re-enrollment could be wiped permanently. Let the loop
                // run one locked runOnce pass to decide, then back off.
                SignalCallResult(DoorbellLoop.SignalOutcome.UNAUTHORIZED)
            }
            else -> when {
                DoorbellWake.consumeLastHoldWoken() -> SignalCallResult(DoorbellLoop.SignalOutcome.WOKEN, elapsedSeconds = elapsed)
                !isNetworkConnected(context) -> SignalCallResult(DoorbellLoop.SignalOutcome.NETWORK_LOST, elapsedSeconds = elapsed)
                else -> SignalCallResult(DoorbellLoop.SignalOutcome.ERROR, elapsedSeconds = elapsed)
            }
        }
    }

    /** The downloader may outlive a rebuilt api (rekey), so resolve it at call time. */
    private fun apiDownload(context: Context, api: HttpAgentApi, secret: String, action: CommandAction.InstallApp, dest: java.io.File): AgentResponse<Unit> =
        api.downloadApk(
            secret,
            action.url,
            dest,
            action.sha256,
            action.sizeBytes,
            partialDir = java.io.File(context.filesDir, "download-partials"),
        )

    /**
     * Queues a shift login (ADR 0009): the local event id is kept so the logout can
     * reference it, and the sync pass uploads it. The server resolves the employee id.
     *
     * Throws when the login cannot be durably queued (encryption or disk failure) after
     * rolling the marker back, so the operator sees the failure instead of a shift that
     * exists only on this device.
     */
    fun shiftLogin(context: Context, employeeId: String) {
        val store = AgentStore(context)
        // Reserve the login id and persist the local marker BEFORE the outbox append. If the
        // process dies between the marker and the append, the device shows a queued shift it
        // can still End Shift (the server treats that logout as a harmless no-op). The reverse
        // order could strand a login in the outbox with no marker, so no logout would ever be
        // sent and the session would leak open server-side.
        val eventId = java.util.UUID.randomUUID().toString()
        if (!store.saveActiveShift(employeeId, eventId)) {
            // The marker did not land: claiming a checked-in shift the device cannot
            // remember is worse than refusing the Check In.
            throw java.io.IOException("shift marker could not be persisted")
        }
        try {
            outbox(context).append(ShiftEvents.LOGIN, ShiftEvents.loginPayload(employeeId), System.currentTimeMillis(), eventId)
        } catch (e: Exception) {
            // A live failure (Keystore, disk) must not leave the marker behind: the shift
            // would look checked in locally while its login event never left the device.
            store.clearActiveShift()
            throw e
        }
        AgentScheduler.syncNow(context)
    }

    /** Debug reset: the queue belongs to the identity being discarded. */
    fun clearOutbox(context: Context) {
        outbox(context).clear()
    }

    /** Queues the logout for the active shift, if any. */
    fun shiftLogout(context: Context) {
        val store = AgentStore(context)
        val active = store.activeShift()
        if (active == null) {
            Log.w(TAG, "shift logout skipped: no active shift on this device")
            return
        }
        outbox(context).append(ShiftEvents.LOGOUT, ShiftEvents.logoutPayload(active.second), System.currentTimeMillis())
        store.clearActiveShift()
        AgentScheduler.syncNow(context)
    }

    /** The outbox file lives in app-private storage, encrypted with its own Keystore key. */
    internal fun outbox(context: Context): EventOutbox =
        EventOutbox(File(context.filesDir, "outbox/events.jsonl"), KeystoreOutboxCipher())

    /**
     * Reconciles per-event dispositions from the upload reply against the active local shift
     * marker (3-14, 3-15): ACCEPTED/DUPLICATE clears the "(queued)" badge; REJECTED clears the
     * active shift marker so Check In re-opens and records the reason for display.
     */
    internal fun applyShiftDispositions(store: AgentStore, dispositions: List<id.cendoryx.agent.core.EventDisposition>) {
        val active = store.activeShift() ?: return
        val match = dispositions.firstOrNull { it.clientEventId == active.second } ?: return
        when (match.disposition) {
            "ACCEPTED", "DUPLICATE" -> store.saveShiftAccepted()
            "REJECTED" -> store.saveShiftRejected(match.reason)
        }
    }

    /**
     * Flushes queued events oldest-sequence-first (agent-v1 §8). One pass per call: a batch
     * that comes back RETRY stays queued for the next pass instead of spinning here.
     */
    private fun flushOutbox(store: AgentStore, api: HttpAgentApi, session: AgentSession, outbox: EventOutbox) {
        val credential = session.state.credential?.secret ?: return
        val pending = outbox.snapshot()
        var index = 0
        while (index < pending.size) {
            val batch = pending.subList(index, minOf(index + 100, pending.size))
            when (val res = api.uploadEvents(credential, batch)) {
                is AgentResponse.Success -> {
                    val reply = res.value
                    val done = reply.dispositions.filter { it.isRemovable() }.map { it.clientEventId }.toSet()
                    outbox.removeAcked(done)
                    applyShiftDispositions(store, reply.dispositions)
                    if (reply.dispositions.any { !it.isRemovable() }) {
                        // The only recoverable refusal here is a stale sequence: the device
                        // kept its identity but its counter fell behind, so the server
                        // answers out_of_order forever. Renumber the unseen events past the
                        // watermark (no-op when nothing is stale) and end the pass — the
                        // snapshot in hand is stale; the next sync uploads fresh numbers
                        // (agent-v1 §8).
                        outbox.renumberAfter(reply.watermark)
                        return
                    }
                    index += batch.size
                }
                is AgentResponse.Unauthorized -> {
                    session.onUnauthorized("event upload refused (HTTP " + res.status + ")")
                    return
                }
                else -> return // network or server hiccup: the outbox keeps everything
            }
        }
    }

    /**
     * Reports the installed-application snapshot when due (roadmap Fase 1): on the first
     * sync after enrollment, when the list changed, or once a day. Large and stable, so it
     * is not part of the heartbeat.
     */
    private fun reportInventory(context: Context, api: HttpAgentApi, session: AgentSession, store: AgentStore) {
        val credential = session.state.credential?.secret ?: return
        val apps = InstalledApps.collect(context)
        if (apps.isEmpty()) return
        val hash = InventoryReport.hashOf(apps)
        if (!InventoryReport.isDue(store.inventoryReportedAt(), store.inventoryHash(), hash, System.currentTimeMillis())) return
        when (val result = api.reportInventory(credential, apps)) {
            is AgentResponse.Success -> {
                val schemas = apps.asSequence().sortedBy { it.packageName }.mapNotNull { app ->
                    val fields = runCatching { AndroidManagedConfig.fields(context, app.packageName) }.getOrNull()
                    fields?.takeIf { it.isNotEmpty() }?.let { mapOf("package" to app.packageName, "fields" to it.map { field -> field.wire() }) }
                }.take(32).toList()
                when (val report = api.reportManagedConfigSchemas(credential, schemas)) {
                    is AgentResponse.Success -> store.saveInventoryReport(hash, System.currentTimeMillis())
                    is AgentResponse.Rejected -> if (report.status == 404 || report.status == 405 || report.status == 401) {
                        // Older servers and legacy bearer installations cannot receive schema reports.
                        store.saveInventoryReport(hash, System.currentTimeMillis())
                    }
                    else -> Unit
                }
            }
            is AgentResponse.Unauthorized -> session.onUnauthorized("inventory refused (HTTP " + result.status + ")")
            else -> Unit // transient; the next pass retries
        }
    }

    /**
     * The transport for one server. An https server is only ever reachable through the
     * pinned Cendoryx CA anchors stored at provisioning (ADR 0032 §4): no pins, no TLS,
     * no TOFU. Dev cleartext http keeps the plain transport.
     */
    private fun transportFor(store: AgentStore, serverUrl: String): UrlConnectionTransport? {
        if (!serverUrl.startsWith("https://", ignoreCase = true)) return UrlConnectionTransport()
        val ctx = sslContextFor(store, serverUrl) ?: return null
        return UrlConnectionTransport(pinnedSslContext = ctx)
    }

    internal fun sslContextFor(store: AgentStore, serverUrl: String): javax.net.ssl.SSLContext? {
        if (!serverUrl.startsWith("https://", ignoreCase = true)) return null
        val pins = try {
            PinnedTrust.parsePins(store.serverPins().joinToString(","))
        } catch (e: IllegalArgumentException) {
            return null
        }
        val keyManagers = if (store.clientCertificate() != null) DeviceKeyStore.keyManagers(store.deviceKeyAlias()) else null
        val clientLeaf = PinnedTrust.clientLeafOf(store.clientCertificate())
        return PinnedTrust.sslContext(pins, keyManagers, clientLeaf)
    }

    fun deviceFacts(
        context: Context,
        store: AgentStore,
        enrollmentNonce: String? = null,
        attestationChallenge: ByteArray? = null,
        keyAlias: String? = null,
    ): DeviceFacts {
        val serial = readSerial(context)
        val alias = keyAlias ?: store.deviceKeyAlias()
        // A CSR lets the server issue a client certificate (ADR 0032 §3). Keygen/CSR failure
        // must not block enrollment: the agent falls back to bearer and reports no csr_der.
        val csr = try {
            val (pub, priv) = DeviceKeyStore.ensureKey(attestationChallenge, alias)
            android.util.Base64.encodeToString(Pkcs10.build("cendoryx-device", pub, priv), android.util.Base64.NO_WRAP)
        } catch (e: Exception) {
            Log.w(TAG, "could not build a CSR; enrolling without one: " + e.javaClass.simpleName)
            null
        }
        return DeviceFacts(
            manufacturer = Build.MANUFACTURER ?: UNKNOWN,
            model = Build.MODEL ?: UNKNOWN,
            sdkInt = Build.VERSION.SDK_INT,
            osRelease = Build.VERSION.RELEASE ?: "",
            agentVersion = BuildConfig.VERSION_NAME,
            serialNumber = serial,
            deviceKey = store.deviceKey(serial),
            csrDerBase64 = csr,
            keySecurityLevel = DeviceKeyStore.keySecurityLevel(alias),
            enrollmentNonce = enrollmentNonce,
            attestationChain = if (attestationChallenge != null) DeviceKeyStore.attestationChainPEM(alias) else null,
        )
    }

    fun heartbeatFacts(context: Context, policyVersionSeen: Long? = null): HeartbeatFacts {
        val store = AgentStore(context)
        val apply = store.policyApplyResult()
        return HeartbeatFacts(
            batteryPercent = batteryPercent(context),
            storageFreeBytes = storageFreeBytes(context),
            agentVersion = BuildConfig.VERSION_NAME,
            osVersion = Build.VERSION.RELEASE.ifBlank { null },
            securityPatch = Build.VERSION.SECURITY_PATCH.ifBlank { null },
            batteryCycleCount = batteryCycleCount(context),
            charging = isCharging(context),
            agentVersionCode = BuildConfig.VERSION_CODE.toLong(),
            policyVersionSeen = policyVersionSeen,
            appliedPolicyVersion = apply?.takeIf { it.allTerminal }?.version,
            policyApplyState = apply?.level(),
            policyRuleStatus = apply?.toWire() ?: emptyList(),
            controlAvailable = RemoteControlAccessibilityService.isEnabled(context),
            agentCapabilities = listOf("kiosk_categories_v1", "kiosk_prereq_install_v1", "kiosk_resume_v1", "kiosk_single_v1"),
            sdkInt = Build.VERSION.SDK_INT,
            supportedAbis = Build.SUPPORTED_ABIS?.toList() ?: emptyList(),
            kioskPauseRemainingMs = store.kioskPauseRemainingMs(),
        ).withNetworkInventory(context)
    }

    private fun reapplyStoredPolicy(
        context: Context,
        store: AgentStore,
        admin: android.content.ComponentName,
        outbox: EventOutbox,
    ): PolicyApplyResult? = synchronized(AndroidPolicyApplier.policyLock) {
        val raw = store.policySnapshot() ?: return@synchronized null
        val obj = runCatching { Json.parseObject(raw) }.getOrNull() ?: return@synchronized null
        val policyId = obj["policy_id"] as? String ?: return@synchronized null
        val version = (obj["version"] as? Long) ?: (obj["version"] as? Int)?.toLong() ?: return@synchronized null
        val publishedAt = obj["published_at"] as? String ?: ""
        val rawRules = obj["rules"] as? Map<*, *> ?: return@synchronized null
        val rulesMap = LinkedHashMap<String, Any?>(rawRules.size)
        for ((k, v) in rawRules) if (k is String) rulesMap[k] = v
        val policy = PublishedAgentPolicy(
            policyId = policyId,
            version = version,
            publishedAt = publishedAt,
            rules = rulesMap,
            kioskPrerequisites = store.policyKioskPrerequisites(),
        )
        val parsed = PolicyRules.parse(rulesMap)
        val applier = AndroidPolicyApplier(context, admin, store)
        val unsupported = parsed.unsupported.map { RuleOutcome(it.rule, RuleApplyState.UNSUPPORTED, it.reason) }
        val result = PolicyApplyResult(version, applier.applyAll(policy, parsed) + unsupported)
        if (!store.savePolicyApply(result)) return@synchronized null
        if (result.allTerminal) {
            outbox.append(
                "policy_applied",
                mapOf("version" to result.version, "state" to result.level()),
                System.currentTimeMillis(),
            )
        }
        result
    }

    /**
     * Identity and network facts (Task 19). IMEI/MEID need READ_PHONE_STATE and the MAC needs
     * Device Owner, both granted to the agent by itself at provisioning; the SSID needs
     * location, which is policy-gated, so without it the SSID is reported as unknown. Every
     * read is best effort: a refusal or missing radio reports null, never a guess.
     */
    @SuppressLint("HardwareIds", "MissingPermission")
    private fun HeartbeatFacts.withNetworkInventory(context: Context): HeartbeatFacts {
        val phoneGranted = context.checkSelfPermission(Manifest.permission.READ_PHONE_STATE) == PackageManager.PERMISSION_GRANTED
        val locationGranted = context.checkSelfPermission(Manifest.permission.ACCESS_FINE_LOCATION) == PackageManager.PERMISSION_GRANTED
        val tm = context.getSystemService(android.telephony.TelephonyManager::class.java)
        val cm = context.getSystemService(android.net.ConnectivityManager::class.java)
        val dpm = context.getSystemService(DevicePolicyManager::class.java)
        val active = runCatching { cm?.activeNetwork }.getOrNull()
        val caps = runCatching { cm?.getNetworkCapabilities(active) }.getOrNull()
        val onWifi = caps?.hasTransport(android.net.NetworkCapabilities.TRANSPORT_WIFI) == true
        @Suppress("DEPRECATION")
        val wifiInfo = if (onWifi) runCatching {
            context.applicationContext.getSystemService(android.net.wifi.WifiManager::class.java)?.connectionInfo
        }.getOrNull() else null
        val ip = runCatching {
            cm?.getLinkProperties(active)?.linkAddresses
                ?.map { it.address }
                ?.firstOrNull { !it.isLoopbackAddress && !it.isLinkLocalAddress }
                ?.hostAddress?.substringBefore('%')
        }.getOrNull()
        return copy(
            imei = if (phoneGranted) NetworkInventory.imei(runCatching { tm?.imei }.getOrNull()) else null,
            meid = if (phoneGranted) NetworkInventory.meid(runCatching { tm?.meid }.getOrNull()) else null,
            wifiMac = NetworkInventory.mac(runCatching {
                dpm?.getWifiMacAddress(CendoryxAdminReceiver.component(context))
            }.getOrNull()),
            wifiSsid = if (onWifi) NetworkInventory.ssid(wifiInfo?.ssid ?: NetworkInventory.UNKNOWN_SSID, locationGranted) else null,
            ipAddress = ip,
            carrier = NetworkInventory.carrier(runCatching { tm?.networkOperatorName }.getOrNull()),
            signalDbm = NetworkInventory.signalDbm(runCatching {
                // getCellSignalStrengths is API 29; Android 9 devices report no signal.
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) tm?.signalStrength?.cellSignalStrengths?.firstOrNull()?.dbm else null
            }.getOrNull()),
        )
    }

    /**
     * The rugged-battery health signal (roadmap Fase 1). The property id is read via
     * reflection because this compileSdk does not ship the constant yet; a device or API
     * level that cannot report it sends null and the dashboard shows nothing, not a claim.
     * OEM extras (Zebra) are additive and deliberately not guessed at.
     */
    /**
     * Self-update (T8, ADR 0015): the server resolved the newest stable agent release and
     * the running build is older. Download through the same credential + SHA-256
     * verification as install_app, then commit a PackageInstaller session — the process
     * DIES committing its own update, so there is no ack to lose: the next heartbeat's
     * version code is the confirmation, and the server stops flagging. The store keeps a
     * hot-loop guard (3 attempts per version, 30 minutes apart) so a broken build cannot
     * turn into an endless reinstall cycle.
     */
    private fun selfUpdateIfDue(
        context: Context,
        store: AgentStore,
        executor: AndroidCommandExecutor,
        downloader: ApkDownloader?,
        update: AgentUpdate,
    ) {
        val now = System.currentTimeMillis()
        if (update.versionCode <= BuildConfig.VERSION_CODE.toLong()) return
        if (!store.selfUpdateDue(update.versionCode, now)) return
        store.recordSelfUpdateAttempt(update.versionCode, now)
        if (downloader == null) return
        // filesDir, not cacheDir: installd may purge cache files at any moment, and a purge
        // landing between download-success and the PackageInstaller session deleted the APK
        // out from under the install (ENOENT observed on the emulator). filesDir is not
        // purgeable; the finally below still removes it.
        val dest = File(context.filesDir, "self-update-" + update.versionCode + ".apk")
        try {
            val action = CommandAction.InstallApp(
                releaseId = update.releaseId, packageName = update.packageName, versionCode = update.versionCode,
                sha256 = update.sha256, sizeBytes = update.sizeBytes, url = update.url,
            )
            when (val res = downloader.download(action, dest)) {
                is AgentResponse.Success -> executor.installApk(update.packageName, dest, update.versionCode)
                is AgentResponse.Unauthorized -> Log.w(TAG, "self-update refused (HTTP " + res.status + ")")
                is AgentResponse.Retryable -> Log.w(TAG, "self-update download failed: " + (res.reason ?: "network"))
                is AgentResponse.Rejected -> Log.w(TAG, "self-update download rejected: " + (res.reason ?: "refused"))
            }
        } catch (e: Exception) {
            Log.w(TAG, "self-update attempt failed", e)
        } finally {
            dest.delete()
        }
    }

    /**
     * ADR 0054: arm the reset-password token on the first synced pass after enrollment (and
     * once on any device enrolled before this existed). Android activates it at once when no
     * lock is set, or after the next unlock otherwise; a stored token is never replaced,
     * because re-arming would restart that wait.
     */
    private fun armResetPasswordToken(context: Context, store: AgentStore) {
        if (store.resetPasswordToken() != null) return
        val dpm = context.getSystemService(DevicePolicyManager::class.java) ?: return
        if (!dpm.isDeviceOwnerApp(context.packageName)) return
        val admin = CendoryxAdminReceiver.component(context)
        val token = ByteArray(32).also { java.security.SecureRandom().nextBytes(it) }
        try {
            if (dpm.setResetPasswordToken(admin, token)) {
                store.setResetPasswordToken(token)
                Log.i(TAG, "reset-password token armed (active=" + dpm.isResetPasswordTokenActive(admin) + ")")
            }
        } catch (e: Exception) {
            Log.w(TAG, "arming the reset-password token failed: " + e.javaClass.simpleName)
        }
    }

    private val locationExecutor = java.util.concurrent.Executors.newSingleThreadExecutor { r ->
        Thread(r, "cendoryx-location").apply { isDaemon = true }
    }
    private val locationInFlight = java.util.concurrent.atomic.AtomicBoolean(false)
    private val lastLocationAttemptElapsedMs = java.util.concurrent.atomic.AtomicLong(0L)
    internal const val LOCATION_MIN_INTERVAL_MS = 60_000L
    internal const val LOCATION_WAKELOCK_TAG = "cendoryx:location-fix"
    internal const val LOCATION_WAKELOCK_TIMEOUT_MS = 60_000L

    internal const val DOWNLOAD_WAKELOCK_TAG = "cendoryx:download"
    // Ceiling for one lane task (a 100 MiB build on a slow link); released as soon as it ends.
    internal const val DOWNLOAD_WAKELOCK_TIMEOUT_MS = 30 * 60_000L

    internal fun <T> runWithLocationWakeLock(context: Context, block: () -> T): T =
        runWithWakeLock(context, LOCATION_WAKELOCK_TAG, LOCATION_WAKELOCK_TIMEOUT_MS, block)

    private fun <T> runWithWakeLock(context: Context, tag: String, timeoutMs: Long, block: () -> T): T {
        val pm = context.applicationContext.getSystemService(android.os.PowerManager::class.java)
        val wl = runCatching {
            pm?.newWakeLock(android.os.PowerManager.PARTIAL_WAKE_LOCK, tag)?.apply {
                setReferenceCounted(false)
                acquire(timeoutMs)
            }
        }.getOrNull()
        return try {
            block()
        } finally {
            runCatching { if (wl?.isHeld == true) wl.release() }
        }
    }

    internal fun shouldStartLocationCollection(
        policyOn: Boolean,
        inFlight: Boolean,
        lastAttemptElapsedMs: Long,
        nowElapsedMs: Long,
        minIntervalMs: Long = LOCATION_MIN_INTERVAL_MS,
    ): Boolean {
        if (!policyOn || inFlight) return false
        if (lastAttemptElapsedMs > 0L && nowElapsedMs - lastAttemptElapsedMs in 0 until minIntervalMs) return false
        return true
    }

    internal fun scheduleLocationCollection(
        policyOn: Boolean,
        nowElapsedMs: Long,
        executor: java.util.concurrent.Executor,
        inFlight: java.util.concurrent.atomic.AtomicBoolean,
        lastAttemptElapsedMs: java.util.concurrent.atomic.AtomicLong,
        minIntervalMs: Long = LOCATION_MIN_INTERVAL_MS,
        collect: () -> Unit,
    ): Boolean {
        if (!shouldStartLocationCollection(policyOn, inFlight.get(), lastAttemptElapsedMs.get(), nowElapsedMs, minIntervalMs)) {
            return false
        }
        if (!inFlight.compareAndSet(false, true)) return false
        lastAttemptElapsedMs.set(nowElapsedMs)
        return try {
            executor.execute {
                try {
                    collect()
                } catch (e: Exception) {
                    Log.w(TAG, "location collection failed: " + e.javaClass.simpleName)
                } finally {
                    inFlight.set(false)
                }
            }
            true
        } catch (_: RuntimeException) {
            inFlight.set(false)
            false
        }
    }

    /**
     * Location collection (T10): when the applied policy's location rule is on, take ONE
     * fix asynchronously off the sync/doorbell thread and queue it through the outbox.
     * Single-flight + cooldown prevent overlapping waits and syncNow() loops. No fix within
     * the wait queues nothing: absence of data is reported honestly, never invented.
     */
    private fun collectLocationIfPolicyAsks(context: Context, store: AgentStore) {
        val snapshot = store.policySnapshot() ?: return
        val rules = try {
            val obj = Json.parseObject(snapshot)
            @Suppress("UNCHECKED_CAST")
            (obj["rules"] as? Map<String, Any?>) ?: emptyMap()
        } catch (e: JsonException) {
            return
        }
        val on = PolicyRules.parse(rules).rules.filterIsInstance<LocationRule>().firstOrNull()?.on ?: false
        val appContext = context.applicationContext
        scheduleLocationCollection(
            policyOn = on,
            nowElapsedMs = android.os.SystemClock.elapsedRealtime(),
            executor = locationExecutor,
            inFlight = locationInFlight,
            lastAttemptElapsedMs = lastLocationAttemptElapsedMs,
        ) {
            runWithLocationWakeLock(appContext) {
                val fix = currentFix(appContext)
                if (fix == null) {
                    Log.i(TAG, "location: policy is on but no fix arrived (provider/permission)")
                    return@runWithLocationWakeLock
                }
                val (payload, takenAtMs) = fix
                outbox(appContext).append("location", payload, takenAtMs)
                Log.i(TAG, "location: queued a fix (" + payload["lat"] + "," + payload["lng"] + ")")
                // Flush inside the same wake lock so the queued fix is actually sent before sleeping.
                if (runOnce(appContext).kind == RunKind.RETRY_LATER) {
                    AgentScheduler.syncNow(appContext)
                }
            }
        }
    }

    /** One fix from any enabled provider; null when none arrives inside the wait. */
    // The DO grant (applyLocation) is what makes this call legal; the guard keeps lint
    // and the platform both honest about who checked.
    @android.annotation.SuppressLint("MissingPermission")
    private fun currentFix(context: Context): Pair<Map<String, Any?>, Long>? {
        val lm = context.getSystemService(android.location.LocationManager::class.java) ?: return null
        val providers = lm.getProviders(true).filter { it != android.location.LocationManager.PASSIVE_PROVIDER }
        if (providers.isEmpty()) return null
        var best: android.location.Location? = null
        val latch = java.util.concurrent.CountDownLatch(1)
        val listener = object : android.location.LocationListener {
            override fun onLocationChanged(location: android.location.Location) {
                // Keep the newest fix, not the first callback: providers race, and a stale
                // last-known from one must not beat a fresh fix from another.
                if (best == null || location.time > best!!.time) best = location
                latch.countDown()
            }
            @Deprecated("unused on API 30+")
            override fun onStatusChanged(p: String?, s: Int, e: android.os.Bundle?) {}
            override fun onProviderEnabled(p: String) {}
            override fun onProviderDisabled(p: String) {}
        }
        try {
            // A null Looper would require the CALLING thread to have one; WorkManager threads
            // do not, so every request threw and the fix was never collected. The callback only
            // counts down the latch, so the main looper is enough and stays cheap.
            val looper = android.os.Looper.getMainLooper()
            for (p in providers) {
                try { lm.requestSingleUpdate(p, listener, looper) } catch (e: Exception) {
                    Log.w(TAG, "location request to " + p + " failed", e)
                }
            }
            val gotOne = latch.await(10, java.util.concurrent.TimeUnit.SECONDS)
            if (gotOne) {
                // A second provider may answer moments later with a fresher fix; a short
                // grace period lets the newest win without paying the full timeout.
                Thread.sleep(300)
            }
            if (!gotOne) {
                // Fall back to the provider's last known fix only if it is fresh enough to
                // be this pass's report (under an hour old), never a stale invention.
                for (p in providers) {
                    val last = try { lm.getLastKnownLocation(p) } catch (_: Exception) { null } ?: continue
                    if (best == null || last.time > best!!.time) best = last
                }
                val fresh = best?.let { System.currentTimeMillis() - it.time < 60 * 60_000L }
                if (fresh != true) return null
            }
        } catch (_: InterruptedException) {
            return null
        } finally {
            try { lm.removeUpdates(listener) } catch (_: Exception) {}
        }
        val loc = best ?: return null
        val out = linkedMapOf<String, Any?>(
            "lat" to loc.latitude, "lng" to loc.longitude,
        )
        if (loc.hasAccuracy()) out["accuracy_m"] = loc.accuracy.toDouble()
        return out to fixTimeMillis(System.currentTimeMillis(), android.os.SystemClock.elapsedRealtimeNanos(), loc.elapsedRealtimeNanos)
    }

    /**
     * When the fix was taken, on the clock that stamps every other event: now minus the fix's
     * age. A last-known point can be up to an hour old and must not read as taken at send.
     */
    internal fun fixTimeMillis(nowMs: Long, nowElapsedNanos: Long, fixElapsedNanos: Long): Long =
        if (fixElapsedNanos <= 0L) nowMs else nowMs - (nowElapsedNanos - fixElapsedNanos).coerceAtLeast(0L) / 1_000_000L

    /** Plug state from the sticky battery intent; null when the device cannot report it. */
    private fun isCharging(context: Context): Boolean? {
        val intent = try {
            context.registerReceiver(null, IntentFilter(Intent.ACTION_BATTERY_CHANGED))
        } catch (_: Exception) {
            null
        } ?: return null
        val plugged = intent.getIntExtra(BatteryManager.EXTRA_PLUGGED, 0)
        val status = intent.getIntExtra(BatteryManager.EXTRA_STATUS, BatteryManager.BATTERY_STATUS_UNKNOWN)
        return plugged != 0 || status == BatteryManager.BATTERY_STATUS_FULL
    }

    private fun batteryCycleCount(context: Context): Int? {
        val bm = context.getSystemService(BatteryManager::class.java) ?: return null
        val propertyId = try {
            BatteryManager::class.java.getField("BATTERY_PROPERTY_CYCLE_COUNT").getInt(null)
        } catch (_: Exception) {
            return null
        }
        val cycles = bm.getLongProperty(propertyId)
        return if (cycles > 0) cycles.toInt() else null
    }

    /**
     * The serial is the only device fact that needs a permission: READ_PHONE_STATE, granted to
     * the agent by itself as Device Owner during provisioning. Without it the agent falls back
     * to a minted device key (ADR 0035) instead of failing enrollment.
     */
    @SuppressLint("HardwareIds", "MissingPermission")
    private fun readSerial(context: Context): String? {
        if (context.checkSelfPermission(Manifest.permission.READ_PHONE_STATE) != PackageManager.PERMISSION_GRANTED) {
            return null
        }
        return try {
            Build.getSerial()
        } catch (e: SecurityException) {
            null
        }
    }

    private fun batteryPercent(context: Context): Int? {
        val manager = context.getSystemService(android.os.BatteryManager::class.java) ?: return null
        val level = manager.getIntProperty(android.os.BatteryManager.BATTERY_PROPERTY_CAPACITY)
        return if (level in 0..100) level else null
    }

    private fun storageFreeBytes(context: Context): Long? = try {
        val stats = StatFs(context.filesDir.absolutePath)
        stats.availableBytes
    } catch (e: IllegalArgumentException) {
        null
    }

    private const val UNKNOWN = "unknown"
}
