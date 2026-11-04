# Dev-only TLS material for the pinned agent transport (ADR 0042). Generates a private
# dev CA, a server leaf valid for localhost/127.0.0.1/10.0.2.2, and prints the SPKI pins
# the provisioning extras must carry. NEVER use these in production; the keys live in
# server/dev/tls/ which is gitignored.
param(
    [string]$OutDir = "$PSScriptRoot\tls",
    [int]$Days = 30
)
$ErrorActionPreference = 'Stop'
$env:JAVA_HOME = "$env:LOCALAPPDATA\cendoryx-tools\jdk-17.0.20.1+1"
$env:Path = "$env:JAVA_HOME\bin;$env:Path"
New-Item -ItemType Directory -Force -Path $OutDir | Out-Null

$caKey = Join-Path $OutDir 'dev-ca-key.pem'
$caCert = Join-Path $OutDir 'dev-ca.pem'
$leafKey = Join-Path $OutDir 'dev-server-key.pem'
$leafCert = Join-Path $OutDir 'dev-server-cert.pem'
$leafCsr = Join-Path $OutDir 'dev-server.csr'

# The CA and leaf are regenerated only when missing, so the pin stays stable across runs.
if (-not (Test-Path $caCert)) {
  openssl req -x509 -newkey rsa:3072 -nodes -keyout $caKey -out $caCert -days $Days `
    -subj '//CN=Cendoryx Dev Agent CA' -addext 'basicConstraints=critical,CA:TRUE' 2>$null | Out-Null
  Write-Output "generated dev CA -> $caCert"
}
# The leaf is regenerated on every run: agents pin the CA, never the leaf, so rotating the
# leaf costs nothing and lets the SAN list follow the host it is reached at (a device on
# WiFi reaches the server by LAN IP; the emulator uses 10.0.2.2).
openssl req -newkey rsa:2048 -nodes -keyout $leafKey -out $leafCsr `
  -subj '//CN=cendoryx-dev-server' 2>$null | Out-Null
$san = 'subjectAltName=DNS:localhost,IP:127.0.0.1,IP:10.0.2.2'
if ($env:CENDORYX_DEV_EXTRA_SAN) { $san = $san + ',' + $env:CENDORYX_DEV_EXTRA_SAN }
$ext = Join-Path $OutDir 'dev-server-ext.cnf'
Set-Content -Path $ext -Value $san
openssl x509 -req -in $leafCsr -CA $caCert -CAkey $caKey -CAcreateserial -days $Days `
  -extfile $ext -out $leafCert 2>$null | Out-Null
Write-Output "generated dev server leaf -> $leafCert ($san)"

$pinCA = (openssl x509 -in $caCert -pubkey -noout | openssl pkey -pubin -outform DER 2>$null | openssl dgst -sha256 -binary | base64)
$pinLeaf = (openssl x509 -in $leafCert -pubkey -noout | openssl pkey -pubin -outform DER 2>$null | openssl dgst -sha256 -binary | base64)
# The Go server presents exactly what is in the cert file: a leaf without its CA leaves
# the agent's pin check with a one-certificate chain, so serve the full chain.
$fullchain = Join-Path $OutDir 'dev-server-fullchain.pem'
Get-Content $leafCert, $caCert | Set-Content $fullchain

# Device Issuing CA: signs the agents' mTLS client certificates (ADR 0032 §3). It is a
# separate CA from the agent-server CA on purpose, so a leaked server cert key cannot mint
# device identities.
$deviceCAKey = Join-Path $OutDir 'dev-device-ca-key.pem'
$deviceCACert = Join-Path $OutDir 'dev-device-ca.pem'
if (-not (Test-Path $deviceCACert)) {
  openssl ecparam -name prime256v1 -genkey -noout -out $deviceCAKey 2>$null
  openssl req -x509 -key $deviceCAKey -out $deviceCACert -days $Days `
    -subj '//CN=Cendoryx Dev Device Issuing CA' -addext 'basicConstraints=critical,CA:TRUE' 2>$null
  Write-Output "generated device issuing CA -> $deviceCACert"
}

Write-Output ("CA SPKI pin   : " + $pinCA)
Write-Output ("leaf SPKI pin : " + $pinLeaf)
Write-Output ("server env    : CENDORYX_TLS_CERT=$fullchain CENDORYX_TLS_KEY=$leafKey")
Write-Output ("agent extras  : --es server_spki_pins `"$pinCA`"")
Write-Output ("mtls env      : CENDORYX_DEVICE_CLIENT_CA=$deviceCACert CENDORYX_DEVICE_CA_CERT=$deviceCACert CENDORYX_DEVICE_CA_KEY=$deviceCAKey")
