/**
 * Android Device Owner provisioning payload for the enrollment QR.
 *
 * The agent reads three keys from `android.app.extra.PROVISIONING_ADMIN_EXTRAS_BUNDLE`
 * (EnrollmentConfig.kt KEY_SERVER / KEY_TOKEN / KEY_PINS; ADR 0014 §3, ADR 0030 §3,
 * ADR 0042):
 *   - `server`: the device listener base URL (the token's `server_address`);
 *   - `token`: the one-time enrollment token;
 *   - `server_spki_pins`: comma-separated base64 SHA-256 SPKI pins. A release agent refuses
 *     an https server without them, so the QR must carry what the server returned.
 *
 * The device-admin download extras are added only when the deployment hosts a release APK
 * (CENDORYX_AGENT_APK_URL + CENDORYX_AGENT_APK_SIGNATURE_CHECKSUM): then the setup wizard of
 * a factory-reset handset downloads and verifies the agent itself. Without them the QR still
 * enrolls an agent that is already installed (adb / StageNow), but cannot provision a blank
 * device. System apps stay enabled on that path: Zebra's scanner stack (DataWedge, OEMConfig)
 * ships as system apps, and lockdown is the kiosk policy's job, not the provisioning's.
 */
export const ADMIN_COMPONENT = "id.cendoryx.agent/.admin.CendoryxAdminReceiver"

export type ProvisioningExtras = {
  server: string
  token: string
  server_spki_pins?: string
}

export type ProvisioningPayload = {
  "android.app.extra.PROVISIONING_DEVICE_ADMIN_COMPONENT_NAME": string
  "android.app.extra.PROVISIONING_ADMIN_EXTRAS_BUNDLE": ProvisioningExtras
  "android.app.extra.PROVISIONING_DEVICE_ADMIN_PACKAGE_DOWNLOAD_LOCATION"?: string
  "android.app.extra.PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM"?: string
  "android.app.extra.PROVISIONING_LEAVE_ALL_SYSTEM_APPS_ENABLED"?: boolean
}

/** The subset of the token issue response the QR is built from. */
export type ProvisioningSource = {
  server_address: string
  token: string
  server_spki_pins?: string[]
  agent_apk_url?: string
  agent_apk_signature_checksum?: string
}

export function provisioningPayload(src: ProvisioningSource): ProvisioningPayload {
  const extras: ProvisioningExtras = { server: src.server_address, token: src.token }
  const pins = (src.server_spki_pins ?? []).map((p) => p.trim()).filter(Boolean)
  if (pins.length > 0) extras.server_spki_pins = pins.join(",")
  const payload: ProvisioningPayload = {
    "android.app.extra.PROVISIONING_DEVICE_ADMIN_COMPONENT_NAME": ADMIN_COMPONENT,
    "android.app.extra.PROVISIONING_ADMIN_EXTRAS_BUNDLE": extras,
  }
  if (src.agent_apk_url && src.agent_apk_signature_checksum) {
    payload["android.app.extra.PROVISIONING_DEVICE_ADMIN_PACKAGE_DOWNLOAD_LOCATION"] = src.agent_apk_url
    payload["android.app.extra.PROVISIONING_DEVICE_ADMIN_SIGNATURE_CHECKSUM"] = src.agent_apk_signature_checksum
    payload["android.app.extra.PROVISIONING_LEAVE_ALL_SYSTEM_APPS_ENABLED"] = true
  }
  return payload
}

/** True when the payload can provision a factory-reset handset on its own. */
export function canProvisionBlankDevice(src: ProvisioningSource): boolean {
  return Boolean(src.agent_apk_url && src.agent_apk_signature_checksum)
}
