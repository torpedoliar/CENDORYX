package id.cendoryx.agent.sync

import android.app.Application
import android.app.Notification
import android.app.NotificationManager
import id.cendoryx.agent.core.DnsFilterSupervisor
import id.cendoryx.agent.core.WebFilterRule
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], application = Application::class)
class DnsFilterNotificationTest {
    private val down = "Web filter not active"

    private fun title(n: Notification?) = n?.extras?.getCharSequence(Notification.EXTRA_TITLE)?.toString()

    private fun field(name: String) = DnsFilterVpnService::class.java.getDeclaredField(name).apply { isAccessible = true }

    // Robolectric cannot establish a tun, so the run's end is driven directly.
    @Test fun notificationStopsClaimingTheFilterIsActiveWhileWaitingToRetry() {
        val service = Robolectric.buildService(DnsFilterVpnService::class.java).create().get()
        val nm = shadowOf(RuntimeEnvironment.getApplication().getSystemService(NotificationManager::class.java))
        val goForeground = DnsFilterVpnService::class.java.getDeclaredMethod("goForeground").apply { isAccessible = true }
        val finishRun = DnsFilterVpnService::class.java
            .getDeclaredMethod("finishRun", Int::class.java, Boolean::class.java, Long::class.java)
            .apply { isAccessible = true }

        // Creates the channel; with no tunnel up the start itself must not claim one.
        goForeground.invoke(service)
        assertEquals(down, title(shadowOf(service).lastForegroundNotification))

        field("rules").set(service, WebFilterRule("blocklist", listOf("example.com")))
        val gen = (field("supervisor").get(service) as DnsFilterSupervisor).beginStart()!!
        service.showState(active = true)
        finishRun.invoke(service, gen, true, 100L)

        assertEquals(down, title(nm.getNotification(2)))
        // A sync pass during the wait goes foreground again and must not say "active" either.
        goForeground.invoke(service)
        assertEquals(down, title(shadowOf(service).lastForegroundNotification))
        service.onDestroy()
    }
}
