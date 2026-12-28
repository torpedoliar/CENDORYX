package licenseserver

import (
	"context"
	"net/http"
	"slices"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	notificationGroupsMax = 100
	// backup and update history read per request; the newest finished run decides.
	notificationRunsMax = 30
)

// Notifications is the bell's answer: problems grouped by kind for one operator. It carries
// ids and names only, never a key, code, license file or error text.
type Notifications struct {
	GeneratedAt time.Time           `json:"generated_at"`
	Unread      int                 `json:"unread"`
	Truncated   bool                `json:"truncated"`
	Groups      []NotificationGroup `json:"groups"`
}

type NotificationGroup struct {
	Key      string    `json:"key"`
	Type     string    `json:"type"`
	Category string    `json:"category"`
	Severity string    `json:"severity"`
	Count    int       `json:"count"`
	LatestAt time.Time `json:"latest_at"`
	Unread   bool      `json:"unread"`
	// ResolvedAt is set in scope=resolved.
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
	// Subject names the one customer or server when count is 1.
	Subject *NotificationSubject `json:"subject"`
}

type NotificationSubject struct {
	CustomerID     string `json:"customer_id"`
	InstallationID string `json:"installation_id,omitempty"`
	Name           string `json:"name"` // the customer's name
}

var severityRank = map[string]int{severityCritical: 0, severityWarning: 1, severityInfo: 2}

// buildNotifications groups the problems one operator may see. Times are cut to microseconds,
// PostgreSQL's precision, so a mark sent back from latest_at really covers it.
func buildNotifications(in problemInput, reads map[string]time.Time, role string, resolved bool, now time.Time) Notifications {
	now = now.UTC().Truncate(time.Microsecond)
	type acc struct {
		group   NotificationGroup
		openAt  time.Time
		open    bool
		members map[string]bool
	}
	groups := map[string]*acc{}
	unread := map[string]bool{}
	for _, p := range buildProblems(now, in) {
		kind := problemKinds[p.Kind]
		if kind.Owner && role != RoleOwner {
			continue
		}
		since := p.Since.UTC().Truncate(time.Microsecond)
		if since.After(now) {
			since = now
		}
		if p.ResolvedAt == nil && since.After(reads[p.Kind]) {
			unread[p.Kind] = true
		}
		if (p.ResolvedAt != nil) != resolved {
			continue
		}
		a := groups[p.Kind]
		if a == nil {
			a = &acc{group: NotificationGroup{Key: p.Kind, Type: p.Kind, Category: kind.Category, Severity: p.Severity}, members: map[string]bool{}}
			groups[p.Kind] = a
		}
		g := &a.group
		if severityRank[p.Severity] < severityRank[g.Severity] {
			g.Severity = p.Severity
		}
		if since.After(g.LatestAt) {
			g.LatestAt = since
		}
		if p.ResolvedAt != nil && (g.ResolvedAt == nil || p.ResolvedAt.After(*g.ResolvedAt)) {
			g.ResolvedAt = p.ResolvedAt
		}
		member := p.InstallationID
		if member == "" {
			member = p.CustomerID
		}
		a.members[member] = true
		g.Count = len(a.members)
		g.Subject = nil
		if g.Count == 1 && p.CustomerID != "" {
			g.Subject = &NotificationSubject{CustomerID: p.CustomerID, InstallationID: p.InstallationID, Name: p.CustomerName}
		}
	}

	out := Notifications{GeneratedAt: now, Unread: len(unread), Groups: []NotificationGroup{}}
	for key, a := range groups {
		a.group.Unread = !resolved && unread[key]
		out.Groups = append(out.Groups, a.group)
	}
	sort.Slice(out.Groups, func(i, j int) bool {
		a, b := out.Groups[i], out.Groups[j]
		if ra, rb := severityRank[a.Severity], severityRank[b.Severity]; ra != rb {
			return ra < rb
		}
		if !a.LatestAt.Equal(b.LatestAt) {
			return a.LatestAt.After(b.LatestAt)
		}
		return a.Key < b.Key
	})
	if len(out.Groups) > notificationGroupsMax {
		out.Groups, out.Truncated = out.Groups[:notificationGroupsMax], true
	}
	return out
}

type notificationReadRequest struct {
	Groups []struct {
		Key  string `json:"key"`
		UpTo string `json:"up_to"`
	} `json:"groups"`
	AllUpTo string `json:"all_up_to"`
}

// readMarks turns a request into group key -> mark. Future times are cut to now.
func readMarks(req notificationReadRequest, role string, now time.Time) (map[string]time.Time, bool) {
	if (req.AllUpTo == "") == (len(req.Groups) == 0) || len(req.Groups) > notificationGroupsMax {
		return nil, false
	}
	parse := func(raw string) (time.Time, bool) {
		t, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return t, false
		}
		if t.After(now) {
			t = now
		}
		return t.UTC().Truncate(time.Microsecond), true
	}
	visible := func(key string) bool {
		kind, ok := problemKinds[key]
		return ok && (!kind.Owner || role == RoleOwner)
	}
	marks := map[string]time.Time{}
	if req.AllUpTo != "" {
		t, ok := parse(req.AllUpTo)
		if !ok {
			return nil, false
		}
		for key := range problemKinds {
			if visible(key) {
				marks[key] = t
			}
		}
		return marks, true
	}
	for _, g := range req.Groups {
		t, ok := parse(g.UpTo)
		if !ok || !visible(g.Key) {
			return nil, false
		}
		if t.After(marks[g.Key]) {
			marks[g.Key] = t
		}
	}
	return marks, true
}

func registerNotificationRoutes(mux *http.ServeMux, opts Options) {
	mux.Handle("GET /v1/notifications", requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, op Operator) {
		scope := r.URL.Query().Get("scope")
		if !slices.Contains([]string{"", "active", "resolved"}, scope) {
			writeError(w, http.StatusBadRequest, "invalid_request", "scope must be active or resolved")
			return
		}
		ctx, now := r.Context(), opts.now()
		in, err := loadProblemState(ctx, opts.Store, now)
		if err == nil {
			in.Tasks, err = opts.Store.ListAttentionTasks(ctx, now)
		}
		if err == nil && op.Role == RoleOwner {
			if in.Backups, err = opts.Store.ListBackupRuns(ctx, notificationRunsMax); err == nil {
				in.Updates, err = opts.Store.ListUpdateRuns(ctx, notificationRunsMax)
			}
		}
		var reads map[string]time.Time
		if err == nil {
			reads, err = opts.Store.ListNotificationReads(ctx, op.ID)
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to build notifications")
			return
		}
		writeJSON(w, http.StatusOK, buildNotifications(in, reads, op.Role, scope == "resolved", now))
	}))
	mux.Handle("POST /v1/notifications/read", requireWriteOrigin(opts, requireRole(opts, RoleViewer, func(w http.ResponseWriter, r *http.Request, op Operator) {
		var req notificationReadRequest
		if err := decodeJSON(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_request", "malformed body")
			return
		}
		marks, ok := readMarks(req, op.Role, opts.now())
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid_request", "send either groups (1-100 known keys with up_to) or all_up_to")
			return
		}
		if err := opts.Store.MarkNotificationsRead(r.Context(), op.ID, marks); err != nil {
			writeError(w, http.StatusInternalServerError, "error", "failed to save")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})))
}

// attentionTaskSQL: overdue open tasks count as expired without changing them here (expiry
// with its side effects stays with the task routes).
const attentionTaskSQL = `WITH t AS (
	SELECT installation_id, action_type, proposed_at,
		CASE WHEN status NOT IN ('succeeded','failed','rejected','expired','cancelled','manual_check_required','manual_recovery_required')
			AND expires_at <= $1 THEN 'expired' ELSE status END AS effective,
		CASE WHEN status NOT IN ('succeeded','failed','rejected','manual_check_required','manual_recovery_required')
			THEN expires_at ELSE COALESCE(finished_at, decided_at, proposed_at) END AS ended_at
	FROM license_remote_task
)
SELECT t.installation_id::text, t.effective, t.ended_at, r.resolved_at
FROM t LEFT JOIN LATERAL (
	SELECT MIN(COALESCE(s.finished_at, s.decided_at, s.proposed_at)) AS resolved_at FROM license_remote_task s
	WHERE s.installation_id = t.installation_id AND s.action_type = t.action_type
		AND s.status = 'succeeded' AND s.proposed_at > t.proposed_at
) r ON true
WHERE t.effective IN ('failed','rejected','expired','manual_check_required','manual_recovery_required')
	AND (t.effective LIKE 'manual%' OR t.ended_at > $2 OR r.resolved_at > $2)`

func (s *PGStore) ListAttentionTasks(ctx context.Context, now time.Time) ([]AttentionTask, error) {
	rows, err := s.pool.Query(ctx, attentionTaskSQL, now, now.Add(-problemResolvedWindow))
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[AttentionTask])
}

func (s *PGStore) ListNotificationReads(ctx context.Context, operatorID string) (map[string]time.Time, error) {
	rows, err := s.pool.Query(ctx, `SELECT group_key, read_up_to FROM license_notification_read WHERE operator_id = $1::uuid`, operatorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var key string
		var at time.Time
		if err := rows.Scan(&key, &at); err != nil {
			return nil, err
		}
		out[key] = at
	}
	return out, rows.Err()
}

// MarkNotificationsRead never moves a stored mark backwards.
func (s *PGStore) MarkNotificationsRead(ctx context.Context, operatorID string, marks map[string]time.Time) error {
	keys, at := make([]string, 0, len(marks)), make([]time.Time, 0, len(marks))
	for k, v := range marks {
		keys, at = append(keys, k), append(at, v)
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO license_notification_read (operator_id, group_key, read_up_to)
		SELECT $1::uuid, k, t FROM unnest($2::text[], $3::timestamptz[]) AS m(k, t)
		ON CONFLICT (operator_id, group_key) DO UPDATE SET read_up_to = GREATEST(license_notification_read.read_up_to, EXCLUDED.read_up_to)`,
		operatorID, keys, at)
	return mapPGErr(err)
}

func (m *MemStore) ListAttentionTasks(_ context.Context, now time.Time) ([]AttentionTask, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cutoff := now.Add(-problemResolvedWindow)
	ended := func(t RemoteTask) time.Time {
		for _, at := range []*time.Time{t.FinishedAt, t.DecidedAt} {
			if at != nil {
				return *at
			}
		}
		return t.ProposedAt
	}
	var out []AttentionTask
	for _, t := range m.remoteTasks {
		a := AttentionTask{InstallationID: t.InstallationID, Status: t.Status, EndedAt: ended(t)}
		if !taskStatusTerminal(t.Status) && !now.Before(t.ExpiresAt) {
			a.Status = TaskStatusExpired
		}
		if a.Status == TaskStatusExpired {
			a.EndedAt = t.ExpiresAt
		}
		if a.Status == TaskStatusSucceeded || a.Status == TaskStatusCancelled || !taskStatusTerminal(a.Status) {
			continue
		}
		for _, s := range m.remoteTasks {
			if s.InstallationID == t.InstallationID && s.ActionType == t.ActionType && s.Status == TaskStatusSucceeded &&
				s.ProposedAt.After(t.ProposedAt) {
				if at := ended(s); a.ResolvedAt == nil || at.Before(*a.ResolvedAt) {
					a.ResolvedAt = &at
				}
			}
		}
		needsPerson := a.Status == TaskStatusManualCheckRequired || a.Status == TaskStatusManualRecoveryRequired
		if needsPerson || a.EndedAt.After(cutoff) || (a.ResolvedAt != nil && a.ResolvedAt.After(cutoff)) {
			out = append(out, a)
		}
	}
	return out, nil
}

func (m *MemStore) ListNotificationReads(_ context.Context, operatorID string) (map[string]time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]time.Time{}
	for k, v := range m.notificationReads[operatorID] {
		out[k] = v
	}
	return out, nil
}

func (m *MemStore) MarkNotificationsRead(_ context.Context, operatorID string, marks map[string]time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.notificationReads == nil {
		m.notificationReads = map[string]map[string]time.Time{}
	}
	if m.notificationReads[operatorID] == nil {
		m.notificationReads[operatorID] = map[string]time.Time{}
	}
	for k, v := range marks {
		if v.After(m.notificationReads[operatorID][k]) {
			m.notificationReads[operatorID][k] = v
		}
	}
	return nil
}
