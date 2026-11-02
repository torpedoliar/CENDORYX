/**
 * PROVISIONAL Android Device Owner provisioning payload.
 *
 * Only these two extras are read by the current agent:
 *   - `android.app.extra.PROVISIONING_ADMIN_EXTRAS_BUNDLE.server` and `.token`
 *     (EnrollmentConfig.kt, keys KEY_SERVER/KEY_TOKEN; ADR 0014 §3, ADR 0030 §3).
 *   - The admin component name is the device-owner receiver from the Android manifest
 *     (ADR 0030 §2).
 *
 * Deliberately absent: PROVISIONING_DEVICE_ADMIN_PACKAGE_DOWNLOAD_LOCATION and
 * PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM. No release-signed APK exists yet
 * (ADR 0030 "Kunci penandatanganan"), so a checksum would be invented and an APK URL
 * would point at a file that cannot be verified. Without those extras this QR is not
 * sufficient to provision a factory-reset device; it is the payload the agent accepts
 * once the APK is installed or staged by another route.
 *
 * Treat the exact key names as provisional until the Android extras contract is final.
 */
export const PROVISIONAL_ADMIN_COMPONENT = "id.cendoryx.agent/.admin.CendoryxAdminReceiver"

export type ProvisionalProvisioningPayload = {
  "android.app.extra.PROVISIONING_DEVICE_ADMIN_COMPONENT_NAME": string
  "android.app.extra.PROVISIONING_ADMIN_EXTRAS_BUNDLE": { server: string; token: string }
}

export function provisionalProvisioningPayload(serverAddress: string, token: string): ProvisionalProvisioningPayload {
  return {
    "android.app.extra.PROVISIONING_DEVICE_ADMIN_COMPONENT_NAME": PROVISIONAL_ADMIN_COMPONENT,
    "android.app.extra.PROVISIONING_ADMIN_EXTRAS_BUNDLE": { server: serverAddress, token },
  }
}
