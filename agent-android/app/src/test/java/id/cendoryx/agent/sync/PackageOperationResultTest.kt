package id.cendoryx.agent.sync

import android.app.PendingIntent
import android.content.pm.PackageInstaller
import id.cendoryx.agent.core.ExecutionResult
import org.junit.Assert.assertEquals
import org.junit.Test

class PackageOperationResultTest {
    @Test fun `package installer can fill in the result on Android 12 and later`() {
        val flags = packageResultPendingIntentFlags(34)
        assertEquals(PendingIntent.FLAG_MUTABLE, flags and (PendingIntent.FLAG_MUTABLE or PendingIntent.FLAG_IMMUTABLE))
    }

    @Test fun `package installer can fill in the result on Android 8 to 11`() {
        val flags = packageResultPendingIntentFlags(26)
        assertEquals(0, flags and (PendingIntent.FLAG_MUTABLE or PendingIntent.FLAG_IMMUTABLE))
    }

    @Test fun `success requires verified package state for either operation`() {
        for (operation in listOf("install", "uninstall")) {
            val status = PackageOperationResult(PackageInstaller.STATUS_SUCCESS, "ignored")
            assertEquals(ExecutionResult.Succeeded, status.toExecutionResult(operation) { null })
            assertEquals(ExecutionResult.Failed("package state was not updated"),
                status.toExecutionResult(operation) { "package state was not updated" })
        }
    }

    @Test fun `platform failures never succeed even if the package is in the desired state`() {
        for (operation in listOf("install", "uninstall")) {
            assertEquals(ExecutionResult.Failed("$operation failed: package blocked"),
                PackageOperationResult(PackageInstaller.STATUS_FAILURE_BLOCKED, "  package blocked  ")
                    .toExecutionResult(operation) { null })
            assertEquals(ExecutionResult.Failed("$operation failed: status 1"),
                PackageOperationResult(PackageInstaller.STATUS_FAILURE, null).toExecutionResult(operation) { null })
            assertEquals(ExecutionResult.Failed("$operation requires user action"),
                PackageOperationResult(PackageInstaller.STATUS_PENDING_USER_ACTION, null).toExecutionResult(operation) { null })
        }
    }

    @Test fun `missing status does not masquerade as a real platform failure`() {
        for (operation in listOf("install", "uninstall")) {
            assertEquals(ExecutionResult.Failed("$operation callback missing status"),
                PackageOperationResult(null, null).toExecutionResult(operation) { null })
        }
    }
}
