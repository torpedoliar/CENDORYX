package central

import (
	"context"
	"sync"
	"time"
)

// MemStore is an in-memory Store with the same compare-and-swap semantics as PGStore. It backs
// unit tests and the HTTP contract test that drives the real runner and executor.
type MemStore struct {
	mu    sync.Mutex
	tasks map[string]Task
}

func NewMemStore() *MemStore { return &MemStore{tasks: map[string]Task{}} }

func (m *MemStore) UpsertPolledTask(_ context.Context, t Task, now time.Time) (Task, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.tasks[t.TaskID]; ok {
		return existing, false, nil
	}
	t.CreatedAt, t.UpdatedAt = now, now
	m.tasks[t.TaskID] = t
	return t, true, nil
}

func (m *MemStore) GetTask(_ context.Context, taskID string) (Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok {
		return Task{}, ErrTaskNotFound
	}
	return t, nil
}

func (m *MemStore) TransitionTask(_ context.Context, taskID, from, to string, mutate func(*Task), now time.Time) (Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok {
		return Task{}, ErrTaskNotFound
	}
	if t.Status != from {
		return Task{}, ErrTaskNotFound
	}
	t.Status = to
	t.UpdatedAt = now
	if mutate != nil {
		mutate(&t)
	}
	m.tasks[taskID] = t
	return t, nil
}

func (m *MemStore) MarkReported(_ context.Context, taskID string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok {
		return ErrTaskNotFound
	}
	t.ReportedAt = &now
	m.tasks[taskID] = t
	return nil
}

func (m *MemStore) RecordReportFailure(_ context.Context, taskID, message string, attempts int, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[taskID]
	if !ok {
		return ErrTaskNotFound
	}
	t.ReportError = message
	t.ReportAttempts = attempts
	t.UpdatedAt = now
	m.tasks[taskID] = t
	return nil
}

func (m *MemStore) ListUnreportedTerminalTasks(_ context.Context, instID string, _ time.Time) ([]Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Task{}
	for _, t := range m.tasks {
		if t.InstallationID != instID || t.ReportedAt != nil {
			continue
		}
		switch t.Status {
		case StatusSucceeded, StatusFailed, StatusRejected, StatusExpired, StatusCancelled,
			StatusManualCheck, StatusManualRecovery:
			out = append(out, t)
		}
	}
	return out, nil
}

func (m *MemStore) ListTasks(_ context.Context, instID string) ([]Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Task{}
	for _, t := range m.tasks {
		if t.InstallationID == instID {
			out = append(out, t)
		}
	}
	return out, nil
}

func (m *MemStore) ListExecutingTasks(_ context.Context, instID string) ([]Task, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Task{}
	for _, t := range m.tasks {
		if t.InstallationID == instID && t.Status == StatusExecuting {
			out = append(out, t)
		}
	}
	return out, nil
}

func (m *MemStore) MarkExecutingOnStartup(_ context.Context, now time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for id, t := range m.tasks {
		if t.Status != StatusExecuting {
			continue
		}
		t.Status = StatusManualCheck
		t.UpdatedAt = now
		m.tasks[id] = t
		n++
	}
	return n, nil
}
