package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/agentapk"
	"github.com/cendoryx/cendoryx/server/internal/attestation"
	"github.com/cendoryx/cendoryx/server/internal/auth"
	"github.com/cendoryx/cendoryx/server/internal/backup"
	"github.com/cendoryx/cendoryx/server/internal/buildinfo"
	"github.com/cendoryx/cendoryx/server/internal/central"
	"github.com/cendoryx/cendoryx/server/internal/config"
	"github.com/cendoryx/cendoryx/server/internal/httpapi"
	"github.com/cendoryx/cendoryx/server/internal/identity"
	"github.com/cendoryx/cendoryx/server/internal/license"
	"github.com/cendoryx/cendoryx/server/internal/licenseserver"
	"github.com/cendoryx/cendoryx/server/internal/mappack"
	"github.com/cendoryx/cendoryx/server/internal/notify"
	"github.com/cendoryx/cendoryx/server/internal/pki"
	"github.com/cendoryx/cendoryx/server/internal/ratelimit"
	"github.com/cendoryx/cendoryx/server/internal/release"
	"github.com/cendoryx/cendoryx/server/internal/remote"
	"github.com/cendoryx/cendoryx/server/internal/secretbox"
	"github.com/cendoryx/cendoryx/server/internal/settings"
	"github.com/cendoryx/cendoryx/server/internal/store"
	"github.com/cendoryx/cendoryx/server/internal/updater"
	"github.com/cendoryx/cendoryx/server/internal/webui"
)

// loadCertPool reads one or more PEM certificates into a verification pool.
func loadCertPool(path string) (*x509.CertPool, error) {
	pemBytes, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, errors.New("no certificates found in the PEM file")
	}
	return pool, nil
}

var configPath = flag.String("config", "", "bootstrap file (default: CENDORYX_CONFIG, then "+config.DefaultBootstrapPath()+" when it exists)")

func main() {
	flag.Parse()
	// Under the Windows service manager (Task 8) the service handler supplies the context
	// and cancels it on Stop; everywhere else SIGINT/SIGTERM do.
	if runAsService() {
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	run(ctx)
}

// run is the whole server: configuration, database, listeners, until ctx ends.
func run(ctx context.Context) {
	// The installers write a bootstrap file (Task 5); dev and CI keep using the environment,
	// which always wins over the file.
	cfg, usedFile, err := config.LoadBootstrap(*configPath)
	if err != nil {
		slog.Error("invalid configuration", "error", err)
		os.Exit(2)
	}
	if usedFile != "" {
		slog.Info("bootstrap file loaded", "path", usedFile)
	}

	// ctx is the process lifetime. Everything that must outlive startup (the API server,
	// the phone-home loop) hangs off it; the short DB-open context below is a separate
	// variable so it can never shadow it.
	opts := httpapi.Options{
		SessionTTL: cfg.SessionTTL,
		LoginPolicy: auth.LoginPolicy{
			MaxAttempts: cfg.LoginMaxAttempts,
			Window:      auth.FailureWindow,
			LockBase:    cfg.LoginLockBase,
			LockCap:     cfg.LoginLockCap,
		},
		LoginLimiter: ratelimit.New(cfg.LoginIPBurst, cfg.LoginIPPerMinute),
		// Enrollment is unauthenticated by design. A token is 256 bits, so this brake only
		// stops noise and casual guessing, not a determined attacker.
		// Limits per token and globally (Task 3); the live settings reconfigure both.
		EnrollLimiter:             ratelimit.New(300, 300),
		EnrollCeiling:             ratelimit.New(1200, 1200),
		PartnerLimiter:            ratelimit.New(10, 6),
		TrustProxy:                cfg.TrustProxy,
		TrustProxyHops:            cfg.TrustProxyHops,
		ForceSecureCookie:         cfg.CookieSecure,
		ListenAddr:                cfg.ListenAddr,
		AgentListenAddr:           cfg.AgentListenAddr,
		AgentPublicURL:            cfg.AgentPublicURL,
		AgentSPKIPins:             cfg.AgentSPKIPins,
		AgentAPKURL:               cfg.AgentAPKURL,
		AgentAPKSignatureChecksum: cfg.AgentAPKSignatureChecksum,
		AgentAPKSHA256:            cfg.AgentAPKSHA256,
		AllowedOrigins:            cfg.AllowedOrigins,
		RequireAgentCert:          cfg.AgentRequireMTLS,
	}
	var box *secretbox.Box
	if cfg.MasterKey != nil {
		b, err := secretbox.New(cfg.MasterKey)
		if err != nil {
			slog.Error("invalid master key", "error", err)
			os.Exit(2)
		}
		box = b
		opts.SecretBox = b
	}
	// The provisioning agent APK (Task 4): uploaded in the dashboard, served to the setup
	// wizard of factory-reset devices.
	if cfg.AgentAPKDir != "" {
		apkStore, err := agentapk.Open(cfg.AgentAPKDir)
		if err != nil {
			slog.Error("agent APK storage unavailable", "error", err)
			os.Exit(2)
		}
		opts.AgentAPK = apkStore
	}
	// Managed PKI (Task 3, ADR 0057): the CAs live in the data dir, sealed under the master
	// key, and are created on first start. Nobody hands the server a certificate file.
	var managed *pki.Managed
	if cfg.ManagedPKI {
		m, created, err := pki.OpenManaged(cfg.DataDir, box, time.Now)
		if err != nil {
			slog.Error("managed certificates unavailable", "error", err)
			os.Exit(2)
		}
		managed = m
		opts.DeviceIssuer = m.DeviceIssuer()
		slog.Info("managed certificates ready", "created", created, "data_dir", cfg.DataDir, "pin", m.Pins()[0],
			"server_ca_not_after", m.ServerCANotAfter().Format(time.DateOnly))
	}
	// The Device Issuing CA signs mTLS client certificates when an enrollment carries a CSR
	// (ADR 0032 §3); it is optional until the agent can present one.
	if cfg.DeviceCACertFile != "" {
		certPEM, err := os.ReadFile(cfg.DeviceCACertFile)
		if err != nil {
			slog.Error("cannot read device issuing CA certificate", "error", err)
			os.Exit(2)
		}
		keyPEM, err := os.ReadFile(cfg.DeviceCAKeyFile)
		if err != nil {
			slog.Error("cannot read device issuing CA key", "error", err)
			os.Exit(2)
		}
		issuer, err := pki.LoadIssuer(certPEM, keyPEM)
		if err != nil {
			slog.Error("invalid device issuing CA", "error", err)
			os.Exit(2)
		}
		opts.DeviceIssuer = issuer
	}
	if cfg.AttestationRootsFile != "" {
		pool, err := loadCertPool(cfg.AttestationRootsFile)
		if err != nil {
			slog.Error("cannot read attestation roots", "error", err)
			os.Exit(2)
		}
		opts.AttestationRoots = pool
	}
	// Google's attestation status list (ADR 0032 §1, ADR 0045): a local snapshot is
	// authoritative for offline/on-prem; a URL is fetched at startup and then refreshed in
	// the background. A failed fetch keeps whatever list is already in force and only logs —
	// the check must never wedge enrollment.
	var statusCache *attestation.StatusCache
	switch {
	case cfg.AttestationStatusFile != "":
		data, err := os.ReadFile(cfg.AttestationStatusFile)
		if err != nil {
			slog.Error("cannot read attestation status file", "error", err)
			os.Exit(2)
		}
		list, err := attestation.LoadRevocationStatus(data)
		if err != nil {
			slog.Error("cannot parse attestation status file", "error", err)
			os.Exit(2)
		}
		statusCache = attestation.NewStatusCache(list)
	case cfg.AttestationStatusURL != "":
		statusCache = attestation.NewStatusCache(nil)
		client := &http.Client{Timeout: 15 * time.Second}
		resp, err := client.Get(cfg.AttestationStatusURL)
		if err != nil {
			slog.Warn("cannot fetch the attestation status list; enforce mode will refuse attested enrollments until a refresh lands", "error", err)
		} else {
			data, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			_ = resp.Body.Close()
			if readErr != nil || resp.StatusCode != http.StatusOK {
				slog.Warn("attestation status fetch failed; enforce mode will refuse attested enrollments until a refresh lands", "status", resp.StatusCode)
			} else if list, err := attestation.LoadRevocationStatus(data); err != nil {
				slog.Warn("attestation status list unusable; enforce mode will refuse attested enrollments until a refresh lands", "error", err)
			} else {
				statusCache.Replace(list)
				slog.Info("attestation status list loaded", "mode", cfg.AttestationStatusMode, "url", cfg.AttestationStatusURL)
			}
		}

	}
	opts.AttestationStatus = statusCache
	opts.AttestationStatusMode = cfg.AttestationStatusMode
	if opts.AttestationStatusMode == "" && statusCache != nil {
		// A configured list is for enforcement unless the operator explicitly downgrades to
		// warn. A failed fetch leaves the cache empty, which checks nothing — the fail-open
		// path stays visible in the startup log either way.
		opts.AttestationStatusMode = "enforce"
	}
	if statusCache != nil {
		slog.Info("attestation status checking enabled", "mode", opts.AttestationStatusMode)
	}
	if statusCache != nil && cfg.AttestationStatusURL != "" && cfg.AttestationStatusRefreshMinutes > 0 {
		refreshCtx, refreshCancel := context.WithCancel(context.Background())
		defer refreshCancel()
		go attestation.StartStatusRefresher(refreshCtx, cfg.AttestationStatusURL,
			time.Duration(cfg.AttestationStatusRefreshMinutes)*time.Minute, statusCache)
	}
	if cfg.AuthEnabled || cfg.DemoReadAPI {
		openCtx, openCancel := context.WithTimeout(context.Background(), 10*time.Second)
		reader, err := store.Open(openCtx, cfg.DatabaseURL)
		openCancel()
		if err != nil {
			slog.Error("cannot open database", "error", err)
			os.Exit(1)
		}
		defer reader.Close()
		opts.Devices = reader
		opts.TenantID = cfg.DemoTenantID
		// Phones get three fifths of the pool; the rest stays free for the dashboard and
		// admin commands however many of them check in at once.
		opts.AgentSlots = max(1, reader.MaxConns()*3/5)
		if cfg.AuthEnabled {
			opts.Auth = reader
			opts.Taxonomy = reader
			opts.Alerts = reader
			opts.Notifications = reader
			opts.Audit = reader
			opts.Commands = reader
			opts.Policies = reader
			opts.Enrollment = reader
			opts.Settings = reader
			opts.Partners = reader
			opts.Agent = reader
			opts.AgentPolicy = reader
			opts.Expiry = reader
			opts.Apps = reader
			opts.Remote = reader
			opts.RemoteHub = remote.NewHub(func(stopCtx context.Context, tenantID, sessionID, reason string) {
				_, _ = reader.FinishRemoteSession(stopCtx, tenantID, sessionID, reason, store.AuditActor{Kind: "system", Identifier: "system:remote-relay"}, time.Now().UTC())
			})
			defer opts.RemoteHub.Close()
			opts.RefusalQueue = httpapi.NewRefusalQueue(reader, httpapi.DefaultRefusalQueueCapacity)
			defer func() {
				drainCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = opts.RefusalQueue.Close(drainCtx)
			}()
			opts.APKDir = cfg.APKDir
			opts.Org = reader
			// Licensing (ADR 0008 / ADR 0059): trusted authority public keys come from the
			// embedded build keyring in release binaries (ignoring CENDORYX_LICENSE_PUBLIC_KEY
			// with a warning), or CENDORYX_LICENSE_PUBLIC_KEY in non-release dev builds.
			ringRes, err := license.ResolveKeyRingWithStatus(cfg.LicensePublicKey)
			if err != nil {
				slog.Error("invalid license public key configuration", "error", err)
				os.Exit(2)
			}
			ring := ringRes.Ring
			licensePolicy := license.Policy{
				RejectStoredV1:   cfg.LicenseRejectV1,
				StrictUnlicensed: cfg.LicenseStrictUnlicensed,
			}
			opts.LicenseTrustSource = ringRes.Source
			opts.LicenseOverrideIgnored = ringRes.OverrideIgnored
			opts.LicensePolicy = licensePolicy
			if ring.Len() > 0 {
				opts.LicenseKeys = ring
				opts.LicenseKey = ring.First()
				opts.License = reader
				slog.Info("license verification enabled", "keys", ring.Len(), "source", ringRes.Source, "override_ignored", ringRes.OverrideIgnored,
					"reject_stored_v1", licensePolicy.RejectStoredV1, "strict_unlicensed", licensePolicy.StrictUnlicensed)
			}
			// Local basemap package (revisi pilot Task 3/4). The signing keys come from a
			// dedicated map keyring (CENDORYX_MAP_PUBLIC_KEY), never the license authority
			// keys; an empty keyring simply means no package can be trusted, and the
			// dashboard falls back. The store is closed on shutdown so its snapshots and
			// the pinned package directory are released.
			if cfg.MapDir != "" {
				mapRing, kerr := license.ParseKeyRing(cfg.MapPublicKey)
				if kerr != nil {
					slog.Error("invalid map public key configuration", "error", kerr)
					os.Exit(2)
				}
				mapStore := mappack.NewStore(cfg.MapDir, mapRing)
				opts.MapPack = mapStore
				// Snapshots go under the data dir, not the OS temp dir (a Windows service's
				// temp is C:\Windows\Temp on the system disk); stale ones are removed here.
				if cfg.DataDir != "" {
					mapStore.UseCacheDir(filepath.Join(cfg.DataDir, "maps-cache"))
				}
				// Hash the national archive now, in the background, so the dashboard never
				// triggers (or waits for) a multi-minute verification.
				mapStore.Warm()
				defer func() { _ = mapStore.Close() }()
				slog.Info("map package configured", "dir", cfg.MapDir, "trusted_keys", mapRing.Len())
			}
			// Self-update lane (T8, ADR 0015): the heartbeat flags a newer stable agent
			// release; the agent confirms by evidence (its next heartbeat reports the new
			// version code), never by an ack that dies with the reinstall.
			opts.AgentPackage = cfg.AgentPackage
			// The doorbell hub (ADR 0031) listens for NOTIFY and wakes held long-polls; a
			// degraded start only means the hold falls through to its timeout, never wrong
			// data, because the cursor — not the note — decides what the agent does.
			hubCtx, hubCancel := context.WithCancel(context.Background())
			defer hubCancel()
			opts.Signals = store.NewSignalHub(hubCtx, cfg.DatabaseURL)
			defer opts.Signals.Close()
			// Expiry is derived state, not an admin decision: an in-process sweeper keeps
			// the command status honest without an external scheduler (ADR 0036).
			go reader.RunExpirySweeper(store.ExpirySweepInterval)
			// Instance settings (pilot plan Task 1): SMTP/Telegram, session length, sign-in
			// throttling and retention are edited in the dashboard and applied without a
			// restart. The environment only seeds the table on first start.
			live, err := startSettings(ctx, reader, cfg)
			if err != nil {
				slog.Error("instance settings unavailable", "error", err)
				os.Exit(2)
			}
			opts.InstanceSettings = live
			opts.Live = liveAuth{live}
			// First-run setup (Task 5): without an admin, a one-time code is printed and
			// everything but the wizard answers "setup required".
			gate, err := startSetup(ctx, reader, cfg)
			if err != nil {
				slog.Error("setup state unavailable", "error", err)
				os.Exit(2)
			}
			opts.Setup = gate
			// Installation identity (Task 10): UUID + sealed Ed25519 keypair, minted once on
			// setup completion or on first startup for pre-Task-10 installations.
			idHolder := &identity.Holder{}
			ensureID := func(c context.Context, actor string) (identity.Identity, error) {
				if box == nil {
					slog.Warn("no master key configured; installation signing keypair skipped")
				}
				return idHolder.Ensure(c, reader, box, actor, time.Now().UTC())
			}
			opts.Identity = idHolder
			opts.EnsureIdentity = ensureID
			if !gate.Pending(ctx) {
				id, err := ensureID(ctx, "server:startup")
				if err != nil {
					slog.Error("installation identity unavailable", "error", err)
					os.Exit(2)
				}
				slog.Info("installation identity ready", "instance_id", id.ID, "key_fingerprint", id.Fingerprint)
			}
			opts.Network = liveNetwork{s: live, pki: managed}
			opts.NetworkStatus = networkStatus(cfg, live, managed)
			defaultBackupDir := ""
			if cfg.DataDir != "" {
				defaultBackupDir = filepath.Join(cfg.DataDir, "backups")
			} else if cfg.APKDir != "" {
				defaultBackupDir = filepath.Join(cfg.APKDir, "_backups")
			}
			diskPath := cfg.DataDir
			if diskPath == "" {
				diskPath = defaultBackupDir
			}
			backupRunner := &backup.Runner{
				DatabaseURL:   cfg.BackupDatabaseURL,
				PgDumpPath:    cfg.PgDumpPath,
				DataDir:       cfg.DataDir,
				APKDir:        cfg.APKDir,
				MapDir:        cfg.MapDir,
				BootstrapPath: usedFile,
				DefaultDir:    defaultBackupDir,
				Store:         reader,
				Settings:      live,
				Now:           time.Now,
			}
			if usedFile == "" {
				backupRunner.BootstrapEnv = backup.EnvBootstrap(os.Getenv)
			}
			opts.BackupRunner = backupRunner
			opts.BackupStore = reader
			opts.HealthReader = reader
			opts.DiskPath = diskPath
			opts.UpdaterURL = cfg.UpdaterURL
			opts.UpdaterToken = cfg.UpdaterToken
			opts.UpdateStore = reader
			opts.CentralURL = cfg.CentralURL
			// An uploaded update file is verified in this process before anything is scheduled
			// (contract 0.6.0 1.4), with the same keys the updater trusts.
			opts.DataDir = cfg.DataDir
			releaseKeys, err := release.ResolveKeyRing(os.Getenv("CENDORYX_RELEASE_PUBLIC_KEYS"))
			if err != nil {
				slog.Error("invalid release public key configuration", "error", err)
				os.Exit(2)
			}
			opts.ReleaseKeys = releaseKeys
			go backupRunner.StartScheduler(ctx)
			live.OnChange(func(s settings.Snapshot) {
				opts.LoginLimiter.Reconfigure(s.LoginIPBurst, float64(s.LoginIPPerMinute))
				opts.EnrollLimiter.Reconfigure(s.EnrollPerTokenPerMinute, float64(s.EnrollPerTokenPerMinute))
				opts.EnrollCeiling.Reconfigure(s.EnrollGlobalPerMinute, float64(s.EnrollGlobalPerMinute))
				if managed != nil {
					// A new agent hostname gets a new leaf now; the listener serves it on
					// the next handshake.
					if changed, err := managed.SetHosts(s.AgentLeafHosts()); err != nil {
						slog.Error("listener certificate not reissued", "error", err)
					} else if changed {
						slog.Info("listener certificate issued", "hosts", strings.Join(managed.LeafHosts(), ","), "not_after", managed.LeafNotAfter().Format(time.RFC3339))
					}
				}
				reader.SetAlertDelivery(store.AlertDelivery{EmailTo: s.AlertEmailTo, TelegramChat: s.AlertTelegramChatID,
					EmailTransport: s.EmailReady(), TelegramTransport: s.TelegramReady()})
			})
			sender := notify.Live(func() notify.Transports {
				s := live.Current()
				return notify.Transports{SMTPAddr: s.SMTPAddr, SMTPFrom: s.SMTPFrom, SMTPUser: s.SMTPUser,
					SMTPPass: s.SMTPPassword, TelegramBotToken: s.TelegramBotToken}
			})
			opts.Notify = sender
			if ring.Len() > 0 {
				reader.SetLicenseVerifier(ring, func() (string, string) {
					id := idHolder.Current()
					return id.ID, id.Fingerprint
				}, licensePolicy)
				lc := &licenseserver.Lifecycle{
					DB:              reader,
					Identity:        idHolder,
					Ring:            ring,
					TrustSource:     ringRes.Source,
					OverrideIgnored: ringRes.OverrideIgnored,
					Version:         buildinfo.Current().Version,
					LastUpdateFunc: func(c context.Context) (string, string, *time.Time) {
						runs, err := reader.ListUpdateRuns(c, 1)
						if err != nil || len(runs) == 0 {
							return "", "", nil
						}
						at := runs[0].StartedAt
						if runs[0].FinishedAt != nil {
							at = *runs[0].FinishedAt
						}
						return runs[0].Status, runs[0].ToVersion, &at
					},
					// Metadata-only console health: aggregated DB health, free disk bytes, certificate
					// presence, updater reachability, and the last backup's status/size/checksum/time.
					// Paths, file names, error text, and device/user data never enter the report.
					// The callback runs under Lifecycle's short health deadline (2-3s), so every
					// local read below honours that context. Any failed or timed-out read leaves its
					// field zeroed rather than inventing a value, and the check-in still proceeds.
					LastHealthFunc: func(c context.Context) *licenseserver.ReportedHealth {
						now := time.Now().UTC()
						var databaseOK bool
						var lastBackup *store.BackupRun
						if metrics, err := reader.InstanceHealthMetrics(c, now); err == nil {
							databaseOK = metrics.DatabaseOK
							lastBackup = metrics.LastBackup
						}
						certsOK := true
						if managed != nil {
							certsOK = managed.ServerCANotAfter().After(now) && managed.DeviceCANotAfter().After(now) && managed.LeafNotAfter().After(now)
						} else if cfg.TLSCertFile == "" {
							// No managed PKI and no static certificate leaves no certificate to report on.
							certsOK = false
						}
						var diskFree int64
						if total, free, err := backup.DiskUsage(diskPath); err == nil && free <= total {
							diskFree = int64(free)
						}
						// Probe the updater only while the health budget is still open, in a child
						// context so an abandoned probe dies before any network handshake.
						updaterReachable := false
						if cfg.UpdaterURL != "" {
							updaterReachable = updater.NewClient(cfg.UpdaterURL, cfg.UpdaterToken).Health(c).Reachable
						}
						return licenseserver.HealthReportFromLocalMetrics(databaseOK, diskFree, certsOK, updaterReachable, lastBackup)
					},
				}
				reader.SetManagedLicenseVerifier(lc.Verify)
				opts.LicenseLifecycle = lc
				initStartupLicensing(ctx, reader, time.Now().UTC())
				go lc.Run(ctx)

				// Central console task queue (Item 258, Task 10): the runner persists tasks,
				// gates them behind the local approval policy, and executes only refresh_status
				// and sync_license in-process. backup_local and upgrade_official stay refused
				// until Task 12+.
				channel := &central.Channel{
					ServerURL: func(c context.Context) string {
						if st, err := lc.Status(c); err == nil && strings.TrimSpace(st.URL) != "" {
							return strings.TrimSpace(st.URL)
						}
						return strings.TrimSpace(cfg.CentralURL)
					},
					Identity: func() identity.Identity { return idHolder.Current() },
					Ring:     ring,
				}
				executor := &central.TaskExecutor{
					Lifecycle: lc,
					License:   &central.LifecycleLicenseSync{Lifecycle: lc, ReportApproved: channel.ReportApproved},
					// backup_local runs the local backup runner only after the task was
					// approved; the archive never leaves this installation.
					Backup: central.RunnerAdapter{Runner: backupRunner},
					// upgrade_official downloads the official, verified bundle, records the
					// update run first, then hands it to the updater.
					Upgrade: &central.OfficialUpgrade{
						ServerURL: func(c context.Context) string {
							if st, err := lc.Status(c); err == nil && strings.TrimSpace(st.URL) != "" {
								return strings.TrimSpace(st.URL)
							}
							return strings.TrimSpace(cfg.CentralURL)
						},
						Identity:    func() identity.Identity { return idHolder.Current() },
						Version:     func() string { return buildinfo.Current().Version },
						UpdateStore: reader,
						Updater:     updater.NewClient(cfg.UpdaterURL, cfg.UpdaterToken),
						// The updater checks the bundle's maintenance window against the
						// installation's signed entitlement. A stored license that cannot be
						// read or parsed fails the task (fail closed); no license at all means
						// the installation is unlicensed and the updater's check is skipped,
						// exactly like the dashboard update path.
						LicensePayload: func(c context.Context) (*license.Payload, error) {
							rec, err := reader.GetInstanceLicense(c)
							if err != nil {
								return nil, err
							}
							if rec == nil {
								return nil, nil
							}
							var lp license.Payload
							if err := json.Unmarshal(rec.Payload, &lp); err != nil {
								return nil, err
							}
							return &lp, nil
						},
						Now: time.Now,
					},
					// Audit rows are tenant-scoped in the MDM trail. The task queue is
					// installation-wide, so the row is written under the first tenant the
					// server knows (single-tenant installs have exactly one); the task id in
					// details keeps it traceable across tenants.
					Audit: func(c context.Context, action, taskID, outcome, actor, mode string) {
						tenants, terr := reader.ExpiryTenants(c)
						if terr != nil || len(tenants) == 0 {
							return
						}
						_ = reader.RecordAdminAudit(c, tenants[0],
							store.AuditActor{Kind: "system", Identifier: "central:task"},
							"central.task."+outcome, map[string]string{"action_type": action, "task_id": taskID, "actor": actor, "approval_mode": mode},
							time.Now().UTC())
					},
				}
				runner := central.NewTaskRunner(idHolder.Current().ID, central.PGStore{DB: reader}, liveCentralPolicy(live), executor, channel)
				// A restart must resolve an upgrade task from the updater's own recorded outcome
				// instead of assuming the worst (or worse, re-running it).
				runner.UpdateRuns = reader
				runner.CurrentID = func() string { return idHolder.Current().ID }
				runner.Audit = func(c context.Context, outcome string, t central.Task) {
					tenants, terr := reader.ExpiryTenants(c)
					if terr != nil || len(tenants) == 0 {
						return
					}
					mode := t.ApprovalMode
					if mode == "" {
						mode = approvalModeFor(t)
					}
					_ = reader.RecordAdminAudit(c, tenants[0],
						store.AuditActor{Kind: "admin", Identifier: t.ApprovedBy},
						"central.task."+outcome, map[string]string{"action_type": t.ActionType, "task_id": t.TaskID, "actor": t.ApprovedBy, "approval_mode": mode},
						time.Now().UTC())
				}
				if err := runner.ReconcileStartup(ctx); err != nil {
					slog.Warn("central task reconciliation failed", "error", err)
				}
				opts.CentralTasks = centralTaskAPI{runner: runner}
				opts.TaskInstallationID = runner.CurrentID // the bell counts what the panel lists
				go runner.Run(ctx, channel.Poll, central.DefaultPollInterval)
			}
			go httpapi.StartUpdateScheduler(ctx, opts)
			// Alert delivery (ADR 0010): the worker always runs and the sender reads the live
			// transports for every message, so configuring SMTP or a bot token in the
			// dashboard starts delivery without a restart. Rows are only queued for channels
			// whose transport is ready (SetAlertDelivery above), so an idle worker is cheap.
			notifyCtx, notifyCancel := context.WithCancel(context.Background())
			defer notifyCancel()
			go reader.RunNotificationWorker(notifyCtx, store.ExpirySweepInterval, func(ctx context.Context, n store.AlertNotification) error {
				return sender.Send(ctx, notify.Message{Channel: n.Channel, Destination: n.Destination, Subject: n.Subject, Body: n.Body})
			})
			slog.Info("authenticated API enabled; writes are audited and every agent endpoint requires a device credential",
				"session_hours", live.Current().SessionHours,
				"login_max_attempts", live.Current().LoginMaxAttempts,
				"email_ready", live.Current().EmailReady(),
				"telegram_ready", live.Current().TelegramReady(),
				"secrets_writable", live.Public().SecretsWritable)
			if len(cfg.AllowedOrigins) > 0 {
				slog.Info("cross-origin dashboard allowed", "origins", strings.Join(cfg.AllowedOrigins, ","))
			}
			if cfg.TrustProxy {
				slog.Info("X-Forwarded-For is trusted for client throttling", "proxies", cfg.TrustProxyHops)
			}
		} else {
			slog.Warn("DEMO READ API ENABLED: unauthenticated, loopback-only, single tenant", "tenant", cfg.DemoTenantID)
		}
	}

	// Certificate health for the dashboard (ADR 0045 follow-up): the listener leaf and the
	// device issuing CA expiries come from the files the server was started with.
	if opts.ServerTLSNotAfter == nil && cfg.TLSCertFile != "" {
		if notAfter, err := certNotAfterOf(cfg.TLSCertFile); err == nil {
			opts.ServerTLSNotAfter = &notAfter
		} else {
			slog.Warn("cannot read the server certificate expiry", "error", err)
		}
	}
	if opts.DeviceCANotAfter == nil && cfg.DeviceCACertFile != "" {
		if notAfter, err := certNotAfterOf(cfg.DeviceCACertFile); err == nil {
			opts.DeviceCANotAfter = &notAfter
		} else {
			slog.Warn("cannot read the device CA expiry", "error", err)
		}
	}

	// The dashboard ships inside the binary (Task 7): same origin, no nginx needed.
	if ui, ok := webui.Handler(); ok {
		opts.WebUI = ui
		slog.Info("embedded dashboard enabled")
	} else {
		slog.Info("this binary carries no dashboard build; serving the API only")
	}
	handler := httpapi.New(opts)
	newServer := func(addr string) *http.Server {
		return &http.Server{
			Addr: addr, Handler: handler, ReadHeaderTimeout: cfg.ReadTimeout,
			ReadTimeout: cfg.ReadTimeout, WriteTimeout: cfg.WriteTimeout,
			// Headers here are tiny (a session cookie and, behind a proxy, one forwarded
			// address). 32 KiB keeps a hostile header block from becoming a large map key.
			MaxHeaderBytes: 32 << 10,
		}
	}
	var tlsCfg *tls.Config
	mtls := cfg.DeviceClientCAFile != ""
	if managed != nil {
		// The leaf comes from the managed PKI on every handshake (renewed, reissued when
		// the hostname changes); device certificates verify against the managed CA.
		tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: managed.GetCertificate,
			ClientCAs: managed.DeviceCAPool(), ClientAuth: tls.VerifyClientCertIfGiven}
		mtls = true
	} else if cfg.TLSCertFile != "" {
		tlsCfg = &tls.Config{MinVersion: tls.VersionTLS12}
		cert, err := tls.LoadX509KeyPair(cfg.TLSCertFile, cfg.TLSKeyFile)
		if err != nil {
			slog.Error("invalid TLS certificate", "error", err)
			os.Exit(2)
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
		// mTLS (ADR 0032 §5): verify the device client certificate cryptographically against
		// the Device Issuing CA; the per-request identity still comes from the fingerprint
		// lookup in the DB (ADR 0043), so this CA check is belt-and-braces, not the auth.
		if cfg.DeviceClientCAFile != "" {
			pool, err := loadCertPool(cfg.DeviceClientCAFile)
			if err != nil {
				slog.Error("invalid device client CA", "error", err)
				os.Exit(2)
			}
			tlsCfg.ClientCAs = pool
			tlsCfg.ClientAuth = tls.VerifyClientCertIfGiven
		}
	}

	errs := make(chan error, 2)
	servers := []*http.Server{}
	serveTLS := func(srv *http.Server, role string) {
		srv.TLSConfig = tlsCfg
		go func() { errs <- srv.ListenAndServeTLS("", "") }()
		slog.Info("Cendoryx listening on TLS", "role", role, "address", srv.Addr, "mtls", mtls, "managed_pki", managed != nil)
	}
	primary := newServer(cfg.ListenAddr)
	servers = append(servers, primary)
	switch {
	case cfg.AgentListenAddr != "":
		// Split listeners (compose deployment): the dashboard listener stays plain HTTP
		// behind the same-host reverse proxy, and devices reach a dedicated TLS listener
		// that terminates mTLS in this process (ADR 0032 §4) — a proxy cannot.
		go func() { errs <- primary.ListenAndServe() }()
		slog.Info("Cendoryx listening", "role", "dashboard", "address", cfg.ListenAddr)
		agent := newServer(cfg.AgentListenAddr)
		// The device port is published on every interface, so it carries only the agent
		// routes and the provisioning APK; the dashboard answers on its own listener.
		agent.Handler = httpapi.NewAgent(handler)
		servers = append(servers, agent)
		serveTLS(agent, "agent")
	case tlsCfg != nil:
		serveTLS(primary, "all")
	default:
		go func() { errs <- primary.ListenAndServe() }()
		slog.Info("Cendoryx listening", "address", cfg.ListenAddr, "demo_read_api", cfg.DemoReadAPI)
	}
	select {
	case err := <-errs:
		if !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server stopped", "error", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		// Held doorbell long-polls (up to 270 s) would otherwise keep Shutdown waiting until
		// its timeout and then be cut. Closing the hub answers every waiter now; the agents
		// run their sync and reconnect to the next instance.
		if opts.Signals != nil {
			opts.Signals.Close()
		}
		if opts.RemoteHub != nil {
			opts.RemoteHub.Close()
		}
		failed := false
		for _, srv := range servers {
			if err := srv.Shutdown(shutCtx); err != nil {
				slog.Error("shutdown failed", "address", srv.Addr, "error", err)
				failed = true
			}
		}
		if opts.RefusalQueue != nil {
			if err := opts.RefusalQueue.Close(shutCtx); err != nil {
				slog.Warn("enrollment refusal queue drain incomplete", "error", err)
			}
		}
		if failed {
			os.Exit(1)
		}
	}
}

// certNotAfterOf reads the FIRST certificate in a PEM file and returns its notAfter.
func certNotAfterOf(path string) (time.Time, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}, err
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" {
		return time.Time{}, errors.New("no certificate PEM block")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return time.Time{}, err
	}
	return cert.NotAfter.UTC(), nil
}

type startupLicenseEvaluator interface {
	AdvanceLicenseHighWaterMark(ctx context.Context, now time.Time, updatedBy string) (time.Time, error)
	ResolveEffectiveLicense(ctx context.Context, tenantID string, now time.Time) store.EffectiveLicense
}

func initStartupLicensing(ctx context.Context, eval startupLicenseEvaluator, now time.Time) {
	if _, err := eval.AdvanceLicenseHighWaterMark(ctx, now, "server:startup"); err != nil {
		slog.Warn("could not advance license high-water mark on startup", "error", err)
	}
	eff := eval.ResolveEffectiveLicense(ctx, "", now)
	if eff.LegacyV1 {
		slog.Warn("legacy v1 license is active; reissue a v2 license before Phase 2 cutoff", "source", eff.Source)
	}
	switch eff.Status {
	case store.LicenseStatusUnlicensed:
		slog.Warn("no active license installed; new device enrollment depends on Phase 2 strict_unlicensed policy", "strict_unlicensed", eff.StrictUnlicensed)
	case store.LicenseStatusInvalid:
		slog.Warn("installed license failed verification; dashboard writes are read-only until recovered", "source", eff.Source, "error", eff.Error)
	case store.LicenseStatusUnavailable:
		slog.Warn("could not evaluate license on startup", "error", eff.Error)
	}
}
