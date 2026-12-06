package id.cendoryx.agent.admin

import android.Manifest
import android.app.Activity
import android.app.Application
import android.app.admin.DevicePolicyManager
import android.content.BroadcastReceiver
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.os.Build
import androidx.work.Configuration
import androidx.work.WorkInfo
import androidx.work.WorkManager
import androidx.work.impl.WorkManagerImpl
import androidx.work.testing.SynchronousExecutor
import androidx.work.testing.WorkManagerTestInitHelper
import id.cendoryx.agent.core.AgentCredential
import id.cendoryx.agent.core.AgentPhase
import id.cendoryx.agent.core.AgentState
import id.cendoryx.agent.core.EnrollmentConfig
import id.cendoryx.agent.store.AgentStore
import id.cendoryx.agent.work.AgentScheduler
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowLog
import java.io.InputStream
import java.io.OutputStream
import java.security.Key
import java.security.KeyStore
import java.security.KeyStoreSpi
import java.security.Provider
import java.security.SecureRandom
import java.security.Security
import java.security.cert.Certificate
import java.security.spec.AlgorithmParameterSpec
import java.util.Collections
import java.util.Date
import java.util.Enumeration
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.Executor
import java.util.concurrent.atomic.AtomicReference
import javax.crypto.KeyGeneratorSpi
import javax.crypto.SecretKey
import javax.crypto.spec.SecretKeySpec

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], application = Application::class)
class UsbProvisionReceiverTest {
    private val app = RuntimeEnvironment.getApplication()
    private val admin = CendoryxAdminReceiver.component(app)
    private val dpm = app.getSystemService(DevicePolicyManager::class.java)
    private val store by lazy { AgentStore(app) }

    private val validServer = "https://mdm.example.co.id:8443/base/"
    private val normalizedServer = "https://mdm.example.co.id:8443/base"
    private val validToken = "tok_super_secret_adb_provision_12345"
    private val validPin = "9/UmRiDUr9Zg+GmhpBOewfuXZN0bJ7c1r/YLMFmWn70="

    @Before
    fun setUp() {
        InMemoryAndroidKeyStoreProvider.install()
        // Isolate WorkManager per test with an in-memory DB and synchronous task executor so
        // Robolectric's per-test TempDirectory teardown never races background SQLite threads
        // or leaks a stale WorkManager singleton across tests.
        val config = Configuration.Builder()
            .setTaskExecutor(SynchronousExecutor())
            .setExecutor(Executor { /* keep enqueued work pending without running network sync */ })
            .build()
        WorkManagerTestInitHelper.initializeTestWorkManager(app, config)
        shadowOf(app).grantPermissions(Manifest.permission.DUMP)
        ShadowLog.clear()
    }

    @After
    fun tearDown() {
        WorkManagerTestInitHelper.closeWorkDatabase()
        WorkManagerImpl.setDelegate(null)
        InMemoryAndroidKeyStoreProvider.uninstall()
    }

    private fun provisionIntent(
        action: String = UsbProvisionReceiver.ACTION_USB_PROVISION,
        server: String? = validServer,
        token: String? = validToken,
        pins: String? = validPin,
    ): Intent = Intent(action).apply {
        component = ComponentName(app, UsbProvisionReceiver::class.java)
        if (server != null) putExtra(EnrollmentConfig.KEY_SERVER, server)
        if (token != null) putExtra(EnrollmentConfig.KEY_TOKEN, token)
        if (pins != null) putExtra(EnrollmentConfig.KEY_PINS, pins)
    }

    private fun sendOrderedProvision(intent: Intent): Pair<Int, String?> {
        val receiver = UsbProvisionReceiver()
        val filter = IntentFilter(intent.action)
        if (Build.VERSION.SDK_INT >= 33) {
            app.registerReceiver(receiver, filter, Context.RECEIVER_EXPORTED)
        } else {
            @Suppress("DEPRECATION")
            app.registerReceiver(receiver, filter)
        }
        val outcome = AtomicReference<Pair<Int, String?>>()
        try {
            val broadcastIntent = Intent(intent).apply { component = null }
            app.sendOrderedBroadcast(
                broadcastIntent,
                null,
                object : BroadcastReceiver() {
                    override fun onReceive(context: Context, intent: Intent) {
                        outcome.set(resultCode to resultData)
                    }
                },
                null,
                Activity.RESULT_CANCELED,
                null,
                null,
            )
            shadowOf(app.mainLooper).idle()
        } finally {
            app.unregisterReceiver(receiver)
        }
        return outcome.get() ?: error("ordered broadcast result callback was not invoked")
    }

    private fun assertNoSecretLeaked(secret: String, resultData: String?) {
        assertFalse("resultData leaked secret", resultData?.contains(secret) == true)
        val logs = ShadowLog.getLogs()
        for (item in logs) {
            assertFalse("log message leaked full secret (${item.tag})", item.msg.contains(secret))
            if (item.tag == "CendoryxUsbProvision") {
                assertFalse(
                    "CendoryxUsbProvision log leaked token prefix",
                    item.msg.contains(secret.take(4)),
                )
            }
        }
    }

    @Test
    fun manifestGuardsReceiverWithDumpPermission() {
        val component = ComponentName(app, UsbProvisionReceiver::class.java)
        val info = app.packageManager.getReceiverInfo(component, 0)
        assertTrue(info.exported)
        assertEquals(Manifest.permission.DUMP, info.permission)
        val resolved = app.packageManager.queryBroadcastReceivers(provisionIntent(), 0)
        assertTrue(resolved.any { it.activityInfo.name == UsbProvisionReceiver::class.java.name })
    }

    @Test
    fun validHttpsProvisioningSavesConfigSchedulesWorkAndReturnsOk() {
        shadowOf(dpm).setDeviceOwner(admin)

        val (code, data) = sendOrderedProvision(provisionIntent())

        assertEquals(Activity.RESULT_OK, code)
        assertEquals(UsbProvisionReceiver.RESULT_OK, data)
        val saved = store.config()
        assertNotNull(saved)
        assertEquals(normalizedServer, saved?.serverUrl)
        assertEquals(validToken, saved?.token)
        assertEquals(listOf(validPin), store.serverPins())
        assertNull(store.configError())

        val wm = WorkManager.getInstance(app)
        val periodic = wm.getWorkInfosForUniqueWork(AgentScheduler.PERIODIC_WORK).get()
        val oneShot = wm.getWorkInfosForUniqueWork(AgentScheduler.ONE_SHOT_WORK).get()
        assertTrue(periodic.any { it.state == WorkInfo.State.ENQUEUED || it.state == WorkInfo.State.RUNNING })
        assertTrue(oneShot.any { it.state == WorkInfo.State.ENQUEUED || it.state == WorkInfo.State.RUNNING })
        assertNoSecretLeaked(validToken, data)
    }

    @Test
    fun reenrollRequiredAcceptsUsbProvisioningAndReturnsOk() {
        shadowOf(dpm).setDeviceOwner(admin)
        store.saveState(AgentState(AgentPhase.REENROLL_REQUIRED, null, "401"))

        val (code, data) = sendOrderedProvision(provisionIntent())

        assertEquals(Activity.RESULT_OK, code)
        assertEquals(UsbProvisionReceiver.RESULT_OK, data)
        assertEquals(AgentPhase.UNENROLLED, store.state().phase)
        assertEquals(validToken, store.enrollmentToken())
        assertNoSecretLeaked(validToken, data)
    }

    @Test
    fun wrongActionReturnsInvalidActionAndDoesNotPersist() {
        shadowOf(dpm).setDeviceOwner(admin)

        val (code, data) = sendOrderedProvision(provisionIntent(action = "id.cendoryx.agent.UNRELATED"))

        assertEquals(Activity.RESULT_CANCELED, code)
        assertEquals(UsbProvisionReceiver.ERR_INVALID_ACTION, data)
        assertNull(store.config())
        assertNoSecretLeaked(validToken, data)
    }

    @Test
    fun notDeviceOwnerReturnsErrNotDeviceOwnerAndDoesNotPersist() {
        val (code, data) = sendOrderedProvision(provisionIntent())

        assertEquals(Activity.RESULT_CANCELED, code)
        assertEquals(UsbProvisionReceiver.ERR_NOT_DEVICE_OWNER, data)
        assertNull(store.config())
        assertNoSecretLeaked(validToken, data)
    }

    @Test
    fun alreadyEnrolledReturnsErrAlreadyEnrolledAndPreservesCredential() {
        shadowOf(dpm).setDeviceOwner(admin)
        val existingCred = AgentCredential("dev-1", "ten-1", "grp-1", "existing-cred-secret", null)
        store.saveState(AgentState(AgentPhase.ENROLLED, existingCred))

        val (code, data) = sendOrderedProvision(provisionIntent())

        assertEquals(Activity.RESULT_CANCELED, code)
        assertEquals(UsbProvisionReceiver.ERR_ALREADY_ENROLLED, data)
        assertEquals(AgentPhase.ENROLLED, store.state().phase)
        assertEquals(existingCred, store.state().credential)
        assertNull(store.enrollmentToken())
        assertNoSecretLeaked(validToken, data)
        assertNoSecretLeaked("existing-cred-secret", data)
    }

    @Test
    fun missingOrBlankServerReturnsErrInvalidServer() {
        shadowOf(dpm).setDeviceOwner(admin)

        for (intent in listOf(
            provisionIntent(server = null, token = null, pins = null),
            provisionIntent(server = null),
            provisionIntent(server = "   "),
        )) {
            val (code, data) = sendOrderedProvision(intent)
            assertEquals(Activity.RESULT_CANCELED, code)
            assertEquals(UsbProvisionReceiver.ERR_INVALID_SERVER, data)
            assertNull(store.config())
            assertNoSecretLeaked(validToken, data)
        }
    }

    @Test
    fun malformedOrCleartextServerReturnsErrInvalidServer() {
        shadowOf(dpm).setDeviceOwner(admin)

        for (badServer in listOf(
            "not-a-url",
            "ftp://mdm.example.co.id",
            "https://mdm.example.co.id/?q=1",
            "http://mdm.example.co.id",
        )) {
            val (code, data) = sendOrderedProvision(provisionIntent(server = badServer))
            assertEquals("failed for $badServer", Activity.RESULT_CANCELED, code)
            assertEquals("failed for $badServer", UsbProvisionReceiver.ERR_INVALID_SERVER, data)
            assertNull(store.config())
            assertNoSecretLeaked(validToken, data)
        }
    }

    @Test
    fun missingOrBlankTokenReturnsErrMissingToken() {
        shadowOf(dpm).setDeviceOwner(admin)

        for (intent in listOf(
            provisionIntent(token = null),
            provisionIntent(token = ""),
            provisionIntent(token = "   "),
        )) {
            val (code, data) = sendOrderedProvision(intent)
            assertEquals(Activity.RESULT_CANCELED, code)
            assertEquals(UsbProvisionReceiver.ERR_MISSING_TOKEN, data)
            assertNull(store.config())
        }
    }

    @Test
    fun malformedTokenReturnsErrInvalidTokenWithoutLeakingToken() {
        shadowOf(dpm).setDeviceOwner(admin)
        val badToken = "tok_bad secret with spaces"

        val (code, data) = sendOrderedProvision(provisionIntent(token = badToken))

        assertEquals(Activity.RESULT_CANCELED, code)
        assertEquals(UsbProvisionReceiver.ERR_INVALID_TOKEN, data)
        assertNull(store.config())
        assertNoSecretLeaked(badToken, data)
    }

    @Test
    fun missingOrBlankPinsOnHttpsReturnsErrMissingPins() {
        shadowOf(dpm).setDeviceOwner(admin)

        for (intent in listOf(
            provisionIntent(pins = null),
            provisionIntent(pins = ""),
            provisionIntent(pins = "   "),
        )) {
            val (code, data) = sendOrderedProvision(intent)
            assertEquals(Activity.RESULT_CANCELED, code)
            assertEquals(UsbProvisionReceiver.ERR_MISSING_PINS, data)
            assertNull(store.config())
            assertNoSecretLeaked(validToken, data)
        }
    }

    @Test
    fun malformedPinsReturnsErrInvalidPins() {
        shadowOf(dpm).setDeviceOwner(admin)

        for (badPins in listOf("not-base64!!", "AAAA")) {
            val (code, data) = sendOrderedProvision(provisionIntent(pins = badPins))
            assertEquals(Activity.RESULT_CANCELED, code)
            assertEquals(UsbProvisionReceiver.ERR_INVALID_PINS, data)
            assertNull(store.config())
            assertNoSecretLeaked(validToken, data)
        }
    }

    @Test
    fun nonStringExtrasAreRejectedWithDeterministicErrorCodes() {
        shadowOf(dpm).setDeviceOwner(admin)

        val badServerIntent = provisionIntent(server = null).apply { putExtra(EnrollmentConfig.KEY_SERVER, 42) }
        val (sCode, sData) = sendOrderedProvision(badServerIntent)
        assertEquals(Activity.RESULT_CANCELED, sCode)
        assertEquals(UsbProvisionReceiver.ERR_INVALID_SERVER, sData)

        val badTokenIntent = provisionIntent(token = null).apply { putExtra(EnrollmentConfig.KEY_TOKEN, 42) }
        val (tCode, tData) = sendOrderedProvision(badTokenIntent)
        assertEquals(Activity.RESULT_CANCELED, tCode)
        assertEquals(UsbProvisionReceiver.ERR_MISSING_TOKEN, tData)
    }

    @Test
    fun persistenceFailureReturnsErrPersistFailedWithoutLeakingToken() {
        shadowOf(dpm).setDeviceOwner(admin)
        InMemoryAndroidKeyStoreProvider.uninstall()

        val (code, data) = sendOrderedProvision(provisionIntent())

        assertEquals(Activity.RESULT_CANCELED, code)
        assertEquals(UsbProvisionReceiver.ERR_PERSIST_FAILED, data)
        assertNoSecretLeaked(validToken, data)
    }

    @Test
    fun unorderedDirectCallWithoutPendingResultDoesNotThrow() {
        shadowOf(dpm).setDeviceOwner(admin)

        UsbProvisionReceiver().onReceive(app, provisionIntent())
        shadowOf(app.mainLooper).idle()

        assertEquals(normalizedServer, store.config()?.serverUrl)
        assertEquals(validToken, store.enrollmentToken())
    }

    class InMemoryAndroidKeyStoreProvider : Provider(NAME, 1.0, "Test AndroidKeyStore") {
        init {
            put("KeyStore.$NAME", InMemoryKeyStoreSpi::class.java.name)
            put("KeyGenerator.AES", InMemoryAesKeyGeneratorSpi::class.java.name)
        }

        class InMemoryKeyStoreSpi : KeyStoreSpi() {
            override fun engineGetKey(alias: String, password: CharArray?): Key? = keys[alias]
            override fun engineGetEntry(alias: String, protParam: KeyStore.ProtectionParameter?): KeyStore.Entry? =
                keys[alias]?.let { KeyStore.SecretKeyEntry(it) }
            override fun engineGetCertificateChain(alias: String): Array<Certificate>? = null
            override fun engineGetCertificate(alias: String): Certificate? = null
            override fun engineGetCreationDate(alias: String): Date? = null
            override fun engineSetKeyEntry(alias: String, key: Key, password: CharArray?, chain: Array<out Certificate>?) {
                if (key is SecretKey) keys[alias] = key
            }
            override fun engineSetKeyEntry(alias: String, key: ByteArray?, chain: Array<out Certificate>?) {}
            override fun engineSetCertificateEntry(alias: String, cert: Certificate?) {}
            override fun engineDeleteEntry(alias: String) { keys.remove(alias) }
            override fun engineAliases(): Enumeration<String> = Collections.enumeration(keys.keys)
            override fun engineContainsAlias(alias: String): Boolean = keys.containsKey(alias)
            override fun engineSize(): Int = keys.size
            override fun engineIsKeyEntry(alias: String): Boolean = keys.containsKey(alias)
            override fun engineIsCertificateEntry(alias: String): Boolean = false
            override fun engineGetCertificateAlias(cert: Certificate?): String? = null
            override fun engineStore(stream: OutputStream?, password: CharArray?) {}
            override fun engineLoad(stream: InputStream?, password: CharArray?) {}
        }

        class InMemoryAesKeyGeneratorSpi : KeyGeneratorSpi() {
            private var alias: String = "cendoryx_agent_secrets_v1"
            private val random = SecureRandom()

            override fun engineInit(random: SecureRandom?) {}

            override fun engineInit(params: AlgorithmParameterSpec?, random: SecureRandom?) {
                if (params is android.security.keystore.KeyGenParameterSpec) {
                    alias = params.keystoreAlias
                }
            }

            override fun engineInit(keysize: Int, random: SecureRandom?) {}

            override fun engineGenerateKey(): SecretKey {
                val raw = ByteArray(32)
                random.nextBytes(raw)
                return SecretKeySpec(raw, "AES").also { keys[alias] = it }
            }
        }

        companion object {
            const val NAME = "AndroidKeyStore"
            private val keys = ConcurrentHashMap<String, SecretKey>()

            fun install() {
                keys.clear()
                Security.removeProvider(NAME)
                Security.insertProviderAt(InMemoryAndroidKeyStoreProvider(), 1)
            }

            fun uninstall() {
                keys.clear()
                Security.removeProvider(NAME)
            }
        }
    }
}
