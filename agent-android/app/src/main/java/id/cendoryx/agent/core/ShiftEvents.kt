package id.cendoryx.agent.core

/**
 * Shift custody events the agent queues in the outbox (ADR 0009, agent-v1 §8). The server
 * resolves the employee id, opens/closes the shift_session and rejects an unknown operator,
 * so the payloads stay minimal and carry no cumulative state (offline replay is normal).
 */
object ShiftEvents {
    const val LOGIN = "shift_login"
    const val LOGOUT = "shift_logout"

    fun loginPayload(employeeId: String): Map<String, Any?> {
        require(employeeId.isNotBlank() && employeeId.length <= 64 && employeeId.trim() == employeeId) {
            "employee id must be 1..64 characters without surrounding blanks"
        }
        return mapOf("operator" to employeeId)
    }

    fun logoutPayload(sessionClientEventId: String): Map<String, Any?> {
        require(sessionClientEventId.isNotBlank()) { "a logout needs the login's client_event_id" }
        return mapOf("session_client_event_id" to sessionClientEventId)
    }
}
