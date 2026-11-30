package id.cendoryx.agent.ui

import android.app.Activity
import android.app.AlertDialog
import android.app.Application
import android.content.DialogInterface
import android.view.View
import android.widget.EditText
import id.cendoryx.agent.core.EventOutbox
import id.cendoryx.agent.core.KioskExitPin
import id.cendoryx.agent.core.PublishedAgentPolicy
import id.cendoryx.agent.store.AgentStore
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.shadows.ShadowAlertDialog
import java.io.File
import java.util.Base64

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], application = Application::class)
class KioskExitGestureTest {
    @get:Rule val tmp = TemporaryFolder()

    @Test fun exitAndWrongPinAreQueuedAsLifecycleEventsWithoutThePin() {
        val activity = Robolectric.buildActivity(Activity::class.java).setup().get()
        val store = AgentStore(activity)
        val salt = ByteArray(16) { it.toByte() }
        val enc = Base64.getEncoder()
        store.savePolicy(PublishedAgentPolicy("kiosk-exit", 1, "", mapOf("kiosk" to mapOf(
            "allowlist" to listOf(activity.packageName, "com.android.settings"),
            "exit_pin" to mapOf(
                "salt" to enc.encodeToString(salt),
                "hash" to enc.encodeToString(KioskExitPin.derive("4821", salt, 100_000, 32)),
                "iterations" to 100_000,
            ),
        ))))
        val outbox = EventOutbox(File(tmp.root, "events.jsonl"))
        var exits = 0
        val header = View(activity)
        KioskExitGesture(activity, store, outbox) { exits++ }.attach(header)

        for (pin in listOf("0000", "4821")) {
            repeat(KioskExitGesture.TAPS) { header.performClick() }
            val dialog = ShadowAlertDialog.getLatestAlertDialog() as AlertDialog
            (shadowOf(dialog).view as EditText).setText(pin)
            dialog.getButton(DialogInterface.BUTTON_POSITIVE).performClick()
            shadowOf(activity.mainLooper).idle() // AlertDialog delivers button clicks via its handler
            val deadline = System.currentTimeMillis() + 10_000
            while (outbox.size() < (if (pin == "0000") 1 else 2) && System.currentTimeMillis() < deadline) Thread.sleep(20)
            shadowOf(activity.mainLooper).idle()
        }

        assertEquals(listOf("kiosk_exit_pin_failed", "kiosk_exit"), outbox.snapshot().map { it.payload["event"] })
        assertEquals(setOf("agent_lifecycle"), outbox.snapshot().map { it.kind }.toSet())
        assertEquals(listOf(setOf("event")), outbox.snapshot().map { it.payload.keys }.distinct())
        assertEquals(1, exits)
    }
}
