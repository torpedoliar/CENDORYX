package store

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/ids"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SettingsChannel is the NOTIFY channel every write to instance_settings signals, so all
// API processes reload without a restart (pilot plan Task 1).
const SettingsChannel = "cendoryx_settings"

// SettingsAudit names who changed instance settings and in which tenant's trail the change
// is recorded. A zero value (seeding at startup) writes no audit row. Action and Details
// optionally record an additional domain audit event inside the same transaction.
type SettingsAudit struct {
	TenantID string
	Actor    AuditActor
	Action   string
	Details  map[string]string
}

// ListInstanceSettings returns every stored setting as raw JSON, keyed by setting key.
func (p *PG) ListInstanceSettings(ctx context.Context) (map[string][]byte, error) {
	rows, err := p.pool.Query(ctx, "SELECT key, value FROM instance_settings")
	if err != nil {
		return nil, fmt.Errorf("read instance settings: %w", err)
	}
	defer rows.Close()
	out := map[string][]byte{}
	for rows.Next() {
		var k string
		var v []byte
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// PutInstanceSettings upserts the given settings in one transaction, notifies every
// listener, and (when audit names a tenant) records instance.settings.update with the
// changed KEYS only: values may be secrets, and the audit trail must never hold them.
// onlyIfAbsent leaves existing keys untouched (used to seed from the environment once).
func (p *PG) PutInstanceSettings(ctx context.Context, values map[string][]byte, updatedBy string, audit SettingsAudit, onlyIfAbsent bool, now time.Time) (int, error) {
	if len(values) == 0 {
		return 0, nil
	}
	if strings.TrimSpace(updatedBy) == "" {
		return 0, errors.New("settings write requires updated_by")
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	write := func(tx pgx.Tx) (int, error) {
		changed := 0
		for _, k := range keys {
			q := `INSERT INTO instance_settings (key, value, updated_by, updated_at) VALUES ($1, $2::jsonb, $3, $4)
				ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at`
			if onlyIfAbsent {
				q = `INSERT INTO instance_settings (key, value, updated_by, updated_at) VALUES ($1, $2::jsonb, $3, $4)
					ON CONFLICT (key) DO NOTHING`
			}
			tag, err := tx.Exec(ctx, q, k, string(values[k]), updatedBy, now.UTC())
			if err != nil {
				return 0, fmt.Errorf("write setting %s: %w", k, err)
			}
			changed += int(tag.RowsAffected())
		}
		if changed > 0 {
			if _, err := tx.Exec(ctx, "SELECT pg_notify($1, $2)", SettingsChannel, strings.Join(keys, ",")); err != nil {
				return 0, fmt.Errorf("notify settings change: %w", err)
			}
		}
		if changed > 0 && audit.TenantID != "" {
			details := map[string]string{"keys": strings.Join(keys, ",")}
			if err := recordAudit(ctx, tx, ids.Normalize(audit.TenantID), nil, audit.Actor, "instance.settings.update", details); err != nil {
				return 0, fmt.Errorf("record audit: %w", err)
			}
			if audit.Action != "" {
				if err := recordAudit(ctx, tx, ids.Normalize(audit.TenantID), nil, audit.Actor, audit.Action, audit.Details); err != nil {
					return 0, fmt.Errorf("record audit: %w", err)
				}
			}
		}
		return changed, nil
	}
	var changed int
	if audit.TenantID != "" {
		err := p.withTenantWrite(ctx, audit.TenantID, func(tx pgx.Tx) error {
			n, err := write(tx)
			changed = n
			return err
		})
		return changed, err
	}
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if changed, err = write(tx); err != nil {
		return 0, err
	}
	return changed, tx.Commit(ctx)
}

// ListenChannel keeps one LISTEN connection on channel for the life of ctx and calls
// onEvent for every notification and after every (re)connect, because notes sent while
// the connection was down are lost and the caller must re-read. It reconnects with backoff.
func ListenChannel(ctx context.Context, databaseURL, channel string, onEvent func(payload string)) {
	backoff := time.Second
	for ctx.Err() == nil {
		err := listenChannelOnce(ctx, databaseURL, channel, onEvent)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
	}
}

func listenChannelOnce(ctx context.Context, databaseURL, channel string, onEvent func(string)) error {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return err
	}
	cfg.MaxConns = 1
	cfg.ConnConfig.RuntimeParams["application_name"] = "cendoryx-settings"
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "LISTEN "+pgx.Identifier{channel}.Sanitize()); err != nil {
		return err
	}
	onEvent("") // connected: anything missed while down is covered by a re-read
	for {
		note, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			return err
		}
		onEvent(note.Payload)
	}
}
