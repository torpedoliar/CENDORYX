# Deployment Packages Implementation Plan

**Goal:** Build both Windows installers and assemble separate beginner-friendly MSI, Linux and Docker packages.

**Design:** Use a detached snapshot of `ea6618f` for MSI. Preserve existing artifacts and signed manifests. Stage fresh MSI copies, existing Linux tarballs and a Docker image export with a Compose file that does not require source checkout.

**Tools:** PowerShell, WiX, Git, Docker Compose, SHA-256.

- [ ] Build MDM and License Server 0.2.3 in a detached workspace using approved PostgreSQL ZIP and public keys. Verify MSI metadata without installing.
- [ ] Stage all eight Linux tarballs. Document architecture, online/offline choice, first setup, HTTPS, backup and upgrade.
- [ ] Export four app images and pinned PostgreSQL for the verified platform. Validate portable Compose with `config -q`; no secrets or TLS keys in package.
- [ ] Write Indonesian README per deployment and SHA-256 lists. Verify layouts, hashes and archive references. Do not run destructive lifecycle tests or publish.

Review focus: no stale MSI mixed with old signed manifests; no private keys; no dependency on source for Docker; no ARM claim without evidence; no claim of elevated MSI lifecycle pass.
