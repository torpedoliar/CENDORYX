package id.cendoryx.agent.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Test

class AgentSessionTest {
    private val credential = AgentCredential("dev-1", "t-1", "g-1", "secret-1", null)

    @Test fun aFreshAgentCannotSync() {
        val session = AgentSession(AgentStateMachine.Initial)
        assertEquals(AgentPhase.UNENROLLED, session.state.phase)
        assertFalse(session.canSync(0L))
    }

    @Test fun enrollmentMakesTheAgentSyncable() {
        val session = AgentSession(AgentStateMachine.Initial)
        session.onEnrolled(credential)
        assertEquals(AgentPhase.ENROLLED, session.state.phase)
        assertEquals(credential, session.state.credential)
        assertNull(session.state.lastError)
        assertTrue(session.canSync(1_000L))
    }

    @Test fun rejectedCredentialClearsItAndDemandsAReenroll() {
        val persisted = mutableListOf<AgentState>()
        val session = AgentSession(AgentState(AgentPhase.ENROLLED, credential), { persisted += it })
        session.onUnauthorized("heartbeat refused (HTTP 401)")

        assertEquals(AgentPhase.REENROLL_REQUIRED, session.state.phase)
        assertNull("the secret must not survive a 401", session.state.credential)
        assertEquals("heartbeat refused (HTTP 401)", session.state.lastError)
        assertFalse(session.canSync(1_000L))
        assertEquals(1, persisted.size)
        assertNull(persisted.single().credential)
    }

    @Test fun repeatedRejectionIsANoOpAndNeverLoops() {
        val persisted = mutableListOf<AgentState>()
        val session = AgentSession(AgentState(AgentPhase.ENROLLED, credential), { persisted += it })
        session.onUnauthorized("401")
        val afterFirst = session.state
        session.onUnauthorized("401")
        session.onUnauthorized("401")
        assertSame("no further transition may be persisted", afterFirst, session.state)
        assertEquals(1, persisted.size)
    }

    @Test fun expiredCredentialIsNotSyncableAndMovesToReenroll() {
        val expiring = credential.copy(expiresAtEpochMs = 5_000L)
        val session = AgentSession(AgentState(AgentPhase.ENROLLED, expiring))
        assertTrue(session.canSync(4_999L))
        assertFalse(session.canSync(5_000L))
        session.onExpired(5_000L)
        assertEquals(AgentPhase.REENROLL_REQUIRED, session.state.phase)
        assertNull(session.state.credential)
    }

    @Test fun aNewQrResetsTheStateMachine() {
        val session = AgentSession(AgentState(AgentPhase.REENROLL_REQUIRED, null, "credential expired"))
        session.onConfigAccepted()
        assertEquals(AgentPhase.UNENROLLED, session.state.phase)
        assertNull(session.state.credential)
        assertNull(session.state.lastError)
        session.onEnrolled(credential)
        assertTrue(session.canSync(0L))
    }

    @Test fun normalizationFailsClosedOnInconsistentState() {
        val enrolledWithoutCredential = AgentStateMachine.normalize(AgentState(AgentPhase.ENROLLED, null))
        assertEquals(AgentPhase.REENROLL_REQUIRED, enrolledWithoutCredential.phase)
        assertNull(enrolledWithoutCredential.credential)

        // An empty secret is the certificate-only enrollment shape (ADR 0032 §3): the agent
        // authenticates over mTLS, so it stays ENROLLED instead of being forced to re-enroll.
        val certOnly = AgentStateMachine.normalize(AgentState(AgentPhase.ENROLLED, credential.copy(secret = "")))
        assertEquals(AgentPhase.ENROLLED, certOnly.phase)

        val noDeviceId = AgentStateMachine.normalize(
            AgentState(AgentPhase.ENROLLED, credential.copy(deviceId = "", secret = "")),
        )
        assertEquals(AgentPhase.REENROLL_REQUIRED, noDeviceId.phase)

        val leftover = AgentStateMachine.normalize(AgentState(AgentPhase.UNENROLLED, credential))
        assertEquals(AgentPhase.UNENROLLED, leftover.phase)
        assertNull(leftover.credential)

        val healthy = AgentStateMachine.normalize(AgentState(AgentPhase.ENROLLED, credential))
        assertEquals(AgentPhase.ENROLLED, healthy.phase)
    }

    @Test fun credentialToStringNeverLeaksTheSecret() {
        assertFalse(credential.toString().contains("secret-1"))
        assertTrue(credential.toString().contains("dev-1"))
    }
}
