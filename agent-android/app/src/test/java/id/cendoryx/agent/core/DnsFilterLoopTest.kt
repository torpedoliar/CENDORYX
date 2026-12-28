package id.cendoryx.agent.core

import java.io.IOException
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class DnsFilterLoopTest {
    @Test fun idleTunnelWaitsInPollWithoutSpinningAndStopsPromptly() {
        val running = AtomicBoolean(true)
        val pollEntered = CountDownLatch(1)
        val stopSignal = CountDownLatch(1)
        val pollCalls = AtomicInteger(0)
        val readCalls = AtomicInteger(0)
        var exitReason: DnsFilterLoop.ExitReason? = null

        val worker = Thread {
            exitReason = DnsFilterLoop.run(
                isRunning = { running.get() },
                poll = {
                    pollCalls.incrementAndGet()
                    pollEntered.countDown()
                    stopSignal.await(2, TimeUnit.SECONDS)
                    DnsFilterLoop.PollOutcome.STOP
                },
                read = {
                    readCalls.incrementAndGet()
                    0
                },
                onPacket = {},
                sleep = {},
            )
        }
        worker.start()
        assertTrue("loop must enter blocking poll", pollEntered.await(1, TimeUnit.SECONDS))
        Thread.sleep(100)
        assertEquals("idle loop must stay parked in poll instead of spinning", 1, pollCalls.get())
        assertEquals("idle loop must not call read without POLLIN", 0, readCalls.get())

        val stopStartNs = System.nanoTime()
        running.set(false)
        stopSignal.countDown()
        worker.join(1_000)
        val elapsedMs = (System.nanoTime() - stopStartNs) / 1_000_000L

        assertTrue("worker must exit promptly after stop", !worker.isAlive)
        assertTrue("stop took too long: ${elapsedMs}ms", elapsedMs < 200L)
        assertEquals(DnsFilterLoop.ExitReason.STOPPED, exitReason)
    }

    @Test fun persistentReadErrorsBackoffAndStopLoop() {
        val sleeps = mutableListOf<Long>()
        var readAttempts = 0
        val reason = DnsFilterLoop.run(
            isRunning = { true },
            poll = { DnsFilterLoop.PollOutcome.READABLE },
            read = {
                readAttempts++
                throw IOException("EBADF")
            },
            onPacket = {},
            sleep = { sleeps += it },
        )

        assertEquals(DnsFilterLoop.ExitReason.TOO_MANY_ERRORS, reason)
        assertEquals(DnsFilterLoop.MAX_CONSECUTIVE_ERRORS, readAttempts)
        assertEquals(DnsFilterLoop.MAX_CONSECUTIVE_ERRORS - 1, sleeps.size)
        assertTrue("backoff must be positive and non-decreasing: $sleeps", sleeps.all { it > 0L } && sleeps.zipWithNext().all { (a, b) -> b >= a })
    }

    @Test fun repeatedZeroReadsBackoffAndStopInsteadOfSpinning() {
        val sleeps = mutableListOf<Long>()
        var readAttempts = 0
        val reason = DnsFilterLoop.run(
            isRunning = { true },
            poll = { DnsFilterLoop.PollOutcome.READABLE },
            read = {
                readAttempts++
                0
            },
            onPacket = {},
            sleep = { sleeps += it },
        )

        assertEquals(DnsFilterLoop.ExitReason.TOO_MANY_ERRORS, reason)
        assertTrue("zero reads must stop boundedly, attempts=$readAttempts", readAttempts <= DnsFilterLoop.MAX_CONSECUTIVE_EMPTY_READS)
        assertTrue("repeated zero reads must sleep before retrying: $sleeps", sleeps.isNotEmpty() && sleeps.all { it > 0L })
    }

    @Test fun eofStopsLoopImmediately() {
        val sleeps = mutableListOf<Long>()
        val reason = DnsFilterLoop.run(
            isRunning = { true },
            poll = { DnsFilterLoop.PollOutcome.READABLE },
            read = { -1 },
            onPacket = {},
            sleep = { sleeps += it },
        )

        assertEquals(DnsFilterLoop.ExitReason.EOF, reason)
        assertTrue("EOF must not sleep or retry", sleeps.isEmpty())
    }

    @Test fun packetReadResetsTransientErrorCount() {
        val delivered = mutableListOf<Int>()
        val sleeps = mutableListOf<Long>()
        var step = 0
        val reason = DnsFilterLoop.run(
            isRunning = { step < 9 },
            poll = { DnsFilterLoop.PollOutcome.READABLE },
            read = {
                step++
                when (step) {
                    1, 2, 3, 4 -> throw IOException("transient")
                    5 -> 42
                    6, 7, 8 -> throw IOException("transient again")
                    else -> 64
                }
            },
            onPacket = { delivered += it },
            sleep = { sleeps += it },
        )

        assertEquals(DnsFilterLoop.ExitReason.STOPPED, reason)
        assertEquals(listOf(42, 64), delivered)
        assertEquals(7, sleeps.size)
    }

    @Test fun pollErrorsBackoffAndExitWhenPersistent() {
        val sleeps = mutableListOf<Long>()
        var pollAttempts = 0
        val reason = DnsFilterLoop.run(
            isRunning = { true },
            poll = {
                pollAttempts++
                DnsFilterLoop.PollOutcome.ERROR
            },
            read = { throw AssertionError("read must not be called on poll error") },
            onPacket = {},
            sleep = { sleeps += it },
        )

        assertEquals(DnsFilterLoop.ExitReason.TOO_MANY_ERRORS, reason)
        assertEquals(DnsFilterLoop.MAX_CONSECUTIVE_ERRORS, pollAttempts)
        assertEquals(DnsFilterLoop.MAX_CONSECUTIVE_ERRORS - 1, sleeps.size)
    }

    @Test fun deadTunEndsAsAFailureThatRestartsUnlessItsGenerationWasCancelled() {
        val fatal = 0x8 or 0x10 or 0x20 // POLLERR, POLLHUP, POLLNVAL
        fun run() = DnsFilterLoop.run(
            isRunning = { true },
            poll = { DnsFilterLoop.pollOutcome(wakeRevents = 0, tunRevents = 0x8, fatalMask = fatal, readMask = 0x1) },
            read = { throw AssertionError("a dead tun is never read") },
            onPacket = {},
            sleep = {},
        )
        val reason = run()
        assertEquals(DnsFilterLoop.ExitReason.TOO_MANY_ERRORS, reason)
        val failed = reason != DnsFilterLoop.ExitReason.STOPPED

        val sup = DnsFilterSupervisor()
        val gen = sup.beginStart()!!
        assertTrue(sup.finish(gen, failed, ruleActive = true, elapsedMs = 100L) is DnsFilterSupervisor.FinishAction.Retry)

        val cancelled = sup.beginStart()!!
        sup.cancel()
        assertEquals(DnsFilterSupervisor.FinishAction.Ignored, sup.finish(cancelled, failed, ruleActive = true, elapsedMs = 100L))

        // The wake pipe is the only requested stop, even when the tun is dying at the same moment.
        assertEquals(DnsFilterLoop.PollOutcome.STOP, DnsFilterLoop.pollOutcome(0x1, 0x8, fatal, 0x1))
    }

    @Test fun supervisorRetriesWithSteppedBackoffAndResetsAfterStableRun() {
        val sup = DnsFilterSupervisor()
        val g1 = sup.beginStart()!!
        val r1 = sup.finish(g1, failed = true, ruleActive = true, elapsedMs = 200L) as DnsFilterSupervisor.FinishAction.Retry
        assertEquals(5_000L, r1.delayMs)

        val g2 = sup.beginRetry(r1.retryGen)!!
        val r2 = sup.finish(g2, failed = true, ruleActive = true, elapsedMs = 200L) as DnsFilterSupervisor.FinishAction.Retry
        assertEquals(30_000L, r2.delayMs)

        val g3 = sup.beginRetry(r2.retryGen)!!
        val r3 = sup.finish(g3, failed = true, ruleActive = true, elapsedMs = 200L) as DnsFilterSupervisor.FinishAction.Retry
        assertEquals(300_000L, r3.delayMs)

        val g4 = sup.beginRetry(r3.retryGen)!!
        val r4 = sup.finish(g4, failed = true, ruleActive = true, elapsedMs = 200L) as DnsFilterSupervisor.FinishAction.Retry
        assertEquals(300_000L, r4.delayMs)

        val g5 = sup.beginRetry(r4.retryGen)!!
        val r5 = sup.finish(g5, failed = true, ruleActive = true, elapsedMs = DnsFilterSupervisor.STABLE_RUN_MS) as DnsFilterSupervisor.FinishAction.Retry
        assertEquals(5_000L, r5.delayMs)
    }

    @Test fun cancelAndRuleOffStopPendingRetryAndPreventRestart() {
        val sup = DnsFilterSupervisor()
        val g1 = sup.beginStart()!!
        val r1 = sup.finish(g1, failed = true, ruleActive = true, elapsedMs = 100L) as DnsFilterSupervisor.FinishAction.Retry

        // Explicit cancel (ACTION_STOP, onRevoke, onDestroy, device release) invalidates pending retry.
        assertTrue(sup.cancel())
        assertEquals(null, sup.beginRetry(r1.retryGen))

        // Failure when rule is off stops cleanly without scheduling a retry.
        val g2 = sup.beginStart()!!
        assertEquals(DnsFilterSupervisor.FinishAction.Stopped, sup.finish(g2, failed = true, ruleActive = false, elapsedMs = 100L))
    }

    @Test fun staleGenerationCannotAttachOrStopNewerGeneration() {
        val sup = DnsFilterSupervisor()
        val oldGen = sup.beginStart()!!
        sup.cancel()
        val newGen = sup.beginStart()!!

        // Old thread returning slowly from establish() cannot attach or tear down newGen.
        assertTrue(!sup.canAttach(oldGen))
        assertTrue(sup.canAttach(newGen))
        assertEquals(DnsFilterSupervisor.FinishAction.Ignored, sup.finish(oldGen, failed = true, ruleActive = true, elapsedMs = 1_000L))
        assertTrue(sup.isRunning())
        assertTrue(sup.canAttach(newGen))
    }

    @Test fun explicitStartDuringBackoffCancelsPendingRetry() {
        val sup = DnsFilterSupervisor()
        val g1 = sup.beginStart()!!
        val r1 = sup.finish(g1, failed = true, ruleActive = true, elapsedMs = 100L) as DnsFilterSupervisor.FinishAction.Retry

        val manualGen = sup.beginStart()!!
        assertTrue(manualGen != r1.retryGen)
        assertEquals(null, sup.beginRetry(r1.retryGen))
        assertTrue(sup.canAttach(manualGen))
    }
}
