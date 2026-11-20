// Command central is the Cendoryx Central authority (roadmap T11, ADR 0050): it registers
// distribution servers, receives their phone-home telemetry, and issues the Ed25519
// licenses those servers activate (ADR 0008). The owner's monitoring view is served at / .
//
//	CENDORYX_CENTRAL_DATABASE_URL=postgres://... go run ./cmd/central
//	CENDORYX_CENTRAL_LISTEN_ADDR=127.0.0.1:18800
//	CENDORYX_CENTRAL_AUTHORITY_KEY=base64-ed25519-private-key   (created by cendoryx-admin license keygen)
//	CENDORYX_CENTRAL_OPERATOR_TOKEN=<random, >= 32 chars>         (the owner's credential)
//
// Two credentials, two jobs:
//   - the operator token (owner only) registers instances, issues licenses and opens the
//     monitoring view;
//   - a registration key (one per instance, shown once) only posts that instance's telemetry.
//
// An instance therefore can never mint its own license.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/cendoryx/cendoryx/server/internal/license"
)

// minOperatorTokenLen keeps the owner credential out of guessing range.
const minOperatorTokenLen = 32

type centralStore struct{ pool *pgxpool.Pool }

type instance struct {
	ID        string
	Name      string
	Platform  string
	Region    string
	CreatedAt time.Time
	// Latest telemetry, filled by the monitoring query.
	SeatsUsed    int
	DeviceCount  int
	AgentVersion string
	LicenseState string
	ReportedAt   *time.Time
}

// backend is what the HTTP surface needs from storage; centralStore implements it.
type backend interface {
	register(ctx context.Context, name, platform, region, keyHash string, now time.Time) (instance, error)
	authenticate(ctx context.Context, keyHash string) (instance, error)
	instanceByID(ctx context.Context, id string) (instance, error)
	reportTelemetry(ctx context.Context, instanceID string, seats, devices int, agentVersion, licenseState string, now time.Time) error
	listInstances(ctx context.Context) ([]instance, error)
}

var errNoInstance = errors.New("no such instance")

func (c *centralStore) register(ctx context.Context, name, platform, region, keyHash string, now time.Time) (instance, error) {
	var out instance
	err := c.pool.QueryRow(ctx, `INSERT INTO central_instance (id, name, platform, region, registration_key_hash, created_at)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, $5) RETURNING id::text, name, platform, region, created_at`,
		name, platform, region, keyHash, now).Scan(&out.ID, &out.Name, &out.Platform, &out.Region, &out.CreatedAt)
	return out, err
}

// authenticate resolves the instance behind a registration key (stored as its SHA-256).
func (c *centralStore) authenticate(ctx context.Context, keyHash string) (instance, error) {
	var out instance
	err := c.pool.QueryRow(ctx, `SELECT id::text, name, platform, region, created_at
		  FROM central_instance WHERE registration_key_hash = $1`, keyHash).
		Scan(&out.ID, &out.Name, &out.Platform, &out.Region, &out.CreatedAt)
	return out, err
}

// instanceByID resolves a registered instance; the id must be a UUID.
func (c *centralStore) instanceByID(ctx context.Context, id string) (instance, error) {
	var out instance
	err := c.pool.QueryRow(ctx, `SELECT id::text, name, platform, region, created_at
		  FROM central_instance WHERE id::text = $1`, id).
		Scan(&out.ID, &out.Name, &out.Platform, &out.Region, &out.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, errNoInstance
	}
	return out, err
}

func (c *centralStore) reportTelemetry(ctx context.Context, instanceID string, seats, devices int, agentVersion, licenseState string, now time.Time) error {
	_, err := c.pool.Exec(ctx, `INSERT INTO central_telemetry (instance_id, reported_at, seats_used, device_count, agent_version, license_state)
		VALUES ($1::uuid, $2, $3, $4, $5, $6)
		ON CONFLICT (instance_id, reported_at) DO UPDATE SET seats_used = EXCLUDED.seats_used, device_count = EXCLUDED.device_count,
		    agent_version = EXCLUDED.agent_version, license_state = EXCLUDED.license_state`,
		instanceID, now.Truncate(time.Minute), seats, devices, agentVersion, licenseState)
	return err
}

func (c *centralStore) listInstances(ctx context.Context) ([]instance, error) {
	rows, err := c.pool.Query(ctx, `SELECT i.id::text, i.name, i.platform, i.region, i.created_at,
		       COALESCE(t.seats_used, 0), COALESCE(t.device_count, 0), COALESCE(t.agent_version, ''),
		       COALESCE(t.license_state, 'never reported'), t.reported_at
		  FROM central_instance i
		  LEFT JOIN LATERAL (SELECT * FROM central_telemetry te
		                      WHERE te.instance_id = i.id ORDER BY reported_at DESC LIMIT 1) t ON true
		 ORDER BY i.created_at, i.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []instance{}
	for rows.Next() {
		var r instance
		if err := rows.Scan(&r.ID, &r.Name, &r.Platform, &r.Region, &r.CreatedAt,
			&r.SeatsUsed, &r.DeviceCount, &r.AgentVersion, &r.LicenseState, &r.ReportedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func main() {
	cfg := struct {
		db       string
		addr     string
		authKey  string
		operator string
	}{}
	cfg.db = os.Getenv("CENDORYX_CENTRAL_DATABASE_URL")
	cfg.addr = os.Getenv("CENDORYX_CENTRAL_LISTEN_ADDR")
	if cfg.addr == "" {
		cfg.addr = "127.0.0.1:18800"
	}
	cfg.authKey = strings.TrimSpace(os.Getenv("CENDORYX_CENTRAL_AUTHORITY_KEY"))
	cfg.operator = strings.TrimSpace(os.Getenv("CENDORYX_CENTRAL_OPERATOR_TOKEN"))
	if cfg.db == "" {
		log.Fatal("CENDORYX_CENTRAL_DATABASE_URL is required")
	}
	if cfg.authKey == "" {
		log.Fatal("CENDORYX_CENTRAL_AUTHORITY_KEY is required (the base64 ed25519 PRIVATE key that signs licenses)")
	}
	if len(cfg.operator) < minOperatorTokenLen {
		log.Fatalf("CENDORYX_CENTRAL_OPERATOR_TOKEN is required (at least %d characters); it guards registration, license issuance and the monitoring view", minOperatorTokenLen)
	}
	privRaw, err := base64.StdEncoding.DecodeString(cfg.authKey)
	if err != nil || len(privRaw) != ed25519.PrivateKeySize {
		log.Fatal("CENDORYX_CENTRAL_AUTHORITY_KEY must be base64 ed25519 private key")
	}
	priv := ed25519.PrivateKey(privRaw)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := pgxpool.New(ctx, cfg.db)
	if err != nil {
		log.Fatalf("connect: %v", err)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		log.Fatalf("ping: %v", err)
	}

	srv := &http.Server{Addr: cfg.addr, Handler: newMux(&centralStore{pool: pool}, priv, cfg.operator),
		ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		_ = srv.Shutdown(context.Background())
	}()
	slog.Info("Cendoryx Central listening", "address", cfg.addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("serve: %v", err)
	}
}

var monitorPage = template.Must(template.New("monitor").Parse(`<!doctype html><title>Cendoryx Central</title><h1>Cendoryx Central</h1>
<table border=1 cellpadding=6><tr><th>Instance</th><th>Platform</th><th>Region</th><th>Seats</th><th>Devices</th><th>Agent</th><th>License</th><th>Last report</th></tr>
{{range .}}<tr><td>{{.Name}}<br><small>{{.ID}}</small></td><td>{{.Platform}}</td><td>{{.Region}}</td><td>{{.SeatsUsed}}</td><td>{{.DeviceCount}}</td><td>{{.AgentVersion}}</td><td>{{.LicenseState}}</td><td>{{if .ReportedAt}}{{.ReportedAt.UTC.Format "2006-01-02T15:04:05Z07:00"}}{{else}}never{{end}}</td></tr>
{{end}}</table>`))

// newMux builds the HTTP surface. operatorToken guards everything except telemetry.
func newMux(c backend, priv ed25519.PrivateKey, operatorToken string) *http.ServeMux {
	mux := http.NewServeMux()
	// The owner registers a distribution server once; the instance keeps the returned
	// registration key (bearer) for telemetry only.
	mux.HandleFunc("POST /v1/central/register", func(w http.ResponseWriter, r *http.Request) {
		if !requireOperator(w, r, operatorToken) {
			return
		}
		var req struct{ Name, Platform, Region string }
		if err := json.NewDecoder(io2limit(r)).Decode(&req); err != nil {
			httpError(w, http.StatusBadRequest, "malformed body")
			return
		}
		req.Name = strings.TrimSpace(req.Name)
		req.Platform = strings.TrimSpace(req.Platform)
		if req.Name == "" || len(req.Name) > 200 || (req.Platform != "saas" && req.Platform != "onprem") {
			httpError(w, http.StatusBadRequest, "name (<= 200 chars) and platform (saas|onprem) are required")
			return
		}
		key := randKey()
		inst, err := c.register(r.Context(), req.Name, req.Platform, strings.TrimSpace(req.Region), sha256Hex(key), time.Now().UTC())
		if err != nil {
			slog.Error("register instance", "error", err)
			httpError(w, http.StatusInternalServerError, "registration failed")
			return
		}
		// The registration key is shown exactly once; the server stores only its hash.
		writeJSON(w, http.StatusCreated, map[string]any{
			"instance_id": inst.ID, "registration_key": key,
		})
	})
	// Phone-home telemetry: bearer = the instance's registration key.
	mux.HandleFunc("POST /v1/central/telemetry", func(w http.ResponseWriter, r *http.Request) {
		inst, ok := authInstance(w, r, c)
		if !ok {
			return
		}
		var req struct {
			SeatsUsed    int    `json:"seats_used"`
			DeviceCount  int    `json:"device_count"`
			AgentVersion string `json:"agent_version"`
			LicenseState string `json:"license_state"`
		}
		if err := json.NewDecoder(io2limit(r)).Decode(&req); err != nil {
			httpError(w, http.StatusBadRequest, "malformed body")
			return
		}
		if req.SeatsUsed < 0 || req.DeviceCount < 0 {
			httpError(w, http.StatusBadRequest, "counts must not be negative")
			return
		}
		if err := c.reportTelemetry(r.Context(), inst.ID, req.SeatsUsed, req.DeviceCount,
			truncate(strings.TrimSpace(req.AgentVersion), 64), truncate(strings.TrimSpace(req.LicenseState), 64), time.Now().UTC()); err != nil {
			slog.Error("telemetry", "error", err)
			httpError(w, http.StatusInternalServerError, "telemetry failed")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	// The owner issues a license for one registered instance: signed with the authority
	// key, ready to activate through cendoryx-admin license activate (T5 is unchanged).
	mux.HandleFunc("POST /v1/central/licenses", func(w http.ResponseWriter, r *http.Request) {
		if !requireOperator(w, r, operatorToken) {
			return
		}
		var req struct {
			InstanceID string `json:"instance_id"`
			Seats      int    `json:"seats"`
			Edition    string `json:"edition"`
			Term       string `json:"term"`
			Months     int    `json:"months"`
		}
		if err := json.NewDecoder(io2limit(r)).Decode(&req); err != nil {
			httpError(w, http.StatusBadRequest, "malformed body")
			return
		}
		if strings.TrimSpace(req.InstanceID) == "" {
			httpError(w, http.StatusBadRequest, "instance_id is required")
			return
		}
		if req.Seats < 1 || !license.Editions[req.Edition] || !license.Terms[req.Term] {
			httpError(w, http.StatusBadRequest, "seats >= 1 and a known edition/term are required")
			return
		}
		if req.Term == "perpetual" {
			httpError(w, http.StatusBadRequest, "perpetual licenses are issued by hand (maintenance window is a contract)")
			return
		}
		inst, err := c.instanceByID(r.Context(), strings.TrimSpace(req.InstanceID))
		if errors.Is(err, errNoInstance) {
			httpError(w, http.StatusNotFound, "unknown instance")
			return
		}
		if err != nil {
			slog.Error("lookup instance", "error", err)
			httpError(w, http.StatusInternalServerError, "lookup failed")
			return
		}
		months := req.Months
		if months <= 0 || months > 36 {
			months = 12
		}
		now := time.Now().UTC()
		expires := now.AddDate(0, months, 0)
		lp := license.Payload{
			InstanceID: inst.ID, Seats: req.Seats, Edition: req.Edition, Term: req.Term,
			IssuedAt: now, ExpiresAt: &expires,
		}
		canonical, err := json.Marshal(lp)
		if err != nil {
			httpError(w, http.StatusInternalServerError, "encode failed")
			return
		}
		sig := ed25519.Sign(priv, canonical)
		file, err := json.Marshal(license.File{License: lp, Signature: base64.StdEncoding.EncodeToString(sig)})
		if err != nil {
			httpError(w, http.StatusInternalServerError, "encode failed")
			return
		}
		slog.Info("license issued", "instance_id", inst.ID, "seats", req.Seats, "edition", req.Edition, "term", req.Term)
		writeJSON(w, http.StatusCreated, json.RawMessage(file))
	})
	// The owner's monitoring view. Browsers authenticate with HTTP Basic (any user name,
	// password = operator token); scripts may send the token as a bearer. Still bind it to a
	// private address and put TLS in front (ADR 0027 posture).
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		if !requireOperator(w, r, operatorToken) {
			return
		}
		insts, err := c.listInstances(r.Context())
		if err != nil {
			httpError(w, http.StatusInternalServerError, "monitoring query failed")
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if err := monitorPage.Execute(w, insts); err != nil {
			slog.Error("render monitoring view", "error", err)
		}
	})
	return mux
}

// requireOperator accepts the operator token as a bearer or as the Basic-auth password,
// compared in constant time. On failure it writes 401 and returns false.
func requireOperator(w http.ResponseWriter, r *http.Request, token string) bool {
	got := ""
	if _, pass, ok := r.BasicAuth(); ok {
		got = pass
	} else if h := r.Header.Get("Authorization"); len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		got = strings.TrimSpace(h[7:])
	}
	if token == "" || got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
		w.Header().Set("WWW-Authenticate", `Basic realm="Cendoryx Central", charset="UTF-8"`)
		httpError(w, http.StatusUnauthorized, "operator token required")
		return false
	}
	return true
}

func authInstance(w http.ResponseWriter, r *http.Request, c backend) (instance, bool) {
	h := r.Header.Get("Authorization")
	const prefix = "bearer "
	if len(h) <= len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		httpError(w, http.StatusUnauthorized, "registration key required")
		return instance{}, false
	}
	inst, err := c.authenticate(r.Context(), sha256Hex(strings.TrimSpace(h[len(prefix):])))
	if err != nil {
		httpError(w, http.StatusUnauthorized, "unknown registration key")
		return instance{}, false
	}
	return inst, true
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func io2limit(r *http.Request) io.Reader { return io.LimitReader(r.Body, 1<<20) }

func httpError(w http.ResponseWriter, code int, reason string) {
	writeJSON(w, code, map[string]string{"status": "error", "reason": reason})
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func randKey() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
