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
}
