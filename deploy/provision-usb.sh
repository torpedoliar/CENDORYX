#!/usr/bin/env bash
# Universal Android USB ADB provisioning script for Cendoryx Agent (all Android 8-14+ brands).
set -euo pipefail

APK_PATH=""
SERIAL=""
SERVER_URL=""
TOKEN=""
PINS=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --apk) APK_PATH="$2"; shift 2 ;;
    --serial) SERIAL="$2"; shift 2 ;;
    --server) SERVER_URL="$2"; shift 2 ;;
    --token) TOKEN="$2"; shift 2 ;;
    --pins) PINS="$2"; shift 2 ;;
    *) echo "Unknown arg: $1" >&2; exit 2 ;;
  esac
done

if [[ -z "$APK_PATH" || -z "$SERVER_URL" || -z "$TOKEN" ]]; then
  echo "Usage: $0 --apk <path.apk> --server <https://host:8443> --token <tok> [--pins <pin1,pin2>] [--serial <id>]" >&2
  exit 2
fi
[[ -f "$APK_PATH" ]] || { echo "APK not found: $APK_PATH" >&2; exit 1; }
if [[ "$SERVER_URL" == https://* && -z "$PINS" ]]; then
  echo "--pins required for https:// release URL" >&2; exit 2
fi

ADB_CMD="${ADB:-adb}"
if [[ -z "$SERIAL" ]]; then
  mapfile -t DEVS < <("$ADB_CMD" devices | awk '$2=="device"{print $1}')
  if [[ ${#DEVS[@]} -eq 0 ]]; then echo "No online ADB devices." >&2; exit 1; fi
  if [[ ${#DEVS[@]} -gt 1 ]]; then echo "Multiple ADB devices (${DEVS[*]}); pass --serial." >&2; exit 1; fi
  SERIAL="${DEVS[0]}"
fi

echo "[1/5] Target device: $SERIAL"
if ! "$ADB_CMD" -s "$SERIAL" shell dumpsys device_policy | grep -q 'package=id\.cendoryx\.agent'; then
  if "$ADB_CMD" -s "$SERIAL" shell dumpsys account | grep -q 'Account {name='; then
    echo "Device has existing accounts. Remove accounts or factory reset (skip Setup Wizard) before Device Owner setup." >&2
    exit 1
  fi
fi

echo "[2/5] Installing APK..."
"$ADB_CMD" -s "$SERIAL" install -r "$APK_PATH"

if ! "$ADB_CMD" -s "$SERIAL" shell dumpsys device_policy | grep -q 'package=id\.cendoryx\.agent'; then
  echo "[3/5] Activating Device Owner..."
  "$ADB_CMD" -s "$SERIAL" shell dpm set-device-owner id.cendoryx.agent/.admin.CendoryxAdminReceiver
else
  echo "[3/5] Device Owner already active for id.cendoryx.agent"
fi

if [[ "$SERVER_URL" =~ ^https?://(127\.0\.0\.1|localhost):([0-9]+) ]]; then
  PORT="${BASH_REMATCH[2]}"
  "$ADB_CMD" -s "$SERIAL" reverse "tcp:$PORT" "tcp:$PORT"
  echo "[4/5] Configured adb reverse tcp:$PORT -> tcp:$PORT"
else
  echo "[4/5] Using direct server URL: $SERVER_URL"
fi

echo "[5/5] Sending USB enrollment config (token redacted)..."
if [[ -n "$PINS" ]]; then
  "$ADB_CMD" -s "$SERIAL" shell am broadcast \
    -n id.cendoryx.agent/.admin.UsbProvisionReceiver \
    -a id.cendoryx.agent.USB_PROVISION \
    --es server "$SERVER_URL" --es token "$TOKEN" --es server_spki_pins "$PINS"
else
  "$ADB_CMD" -s "$SERIAL" shell am broadcast \
    -n id.cendoryx.agent/.admin.UsbProvisionReceiver \
    -a id.cendoryx.agent.USB_PROVISION \
    --es server "$SERVER_URL" --es token "$TOKEN"
fi

"$ADB_CMD" -s "$SERIAL" shell am start -n id.cendoryx.agent/.ui.StatusActivity >/dev/null
echo "OK: USB provisioning triggered on $SERIAL."
