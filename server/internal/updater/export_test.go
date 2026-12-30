package updater

import (
	"errors"
	"os"
	"time"

	"github.com/cendoryx/cendoryx/server/internal/license"
)

// DBForTest stands in for PostgreSQL and its tools.
type DBForTest = dbOps

func (e *Engine) SetDBForTest(db DBForTest) { e.testDB = &db }

// SetStepHookForTest calls fn once a step is logged, before its work.
func (e *Engine) SetStepHookForTest(fn func(step string)) { e.onStep = fn }

// NewStoppedEngineForTest builds an engine that has not looked for an interrupted run yet.
func NewStoppedEngineForTest(cfg Config, keys license.KeyRing, svc ServiceController) *Engine {
	return newEngine(cfg, keys, svc)
}

func (e *Engine) RecoverForTest() { e.recoverInterrupted() }

// SetTimeoutsForTest shortens the step budget and the wait for PostgreSQL.
func SetTimeoutsForTest(step, dbStart time.Duration) func() {
	prevStep, prevDB := stepTimeout, dbStartTimeout
	stepTimeout, dbStartTimeout = step, dbStart
	return func() { stepTimeout, dbStartTimeout = prevStep, prevDB }
}

// SetReplacePointForTest calls cut between the changes the updater makes to its own file.
func SetReplacePointForTest(cut func()) func() {
	replacePoint = cut
	return func() { replacePoint = func() {} }
}

// SetNoHardLinksForTest makes the updater's self-replacement fall back to a copy.
func SetNoHardLinksForTest() func() {
	linkFn = func(string, string) error { return errors.New("hard links not supported") }
	return func() { linkFn = os.Link }
}

// SetCopyBinaryHookForTest runs hook before each binary copy; its error fails that copy.
func SetCopyBinaryHookForTest(hook func(dst string) error) func() {
	copyBinaryFn = func(src, dst string, mode os.FileMode) error {
		if err := hook(dst); err != nil {
			return err
		}
		return copyFileMode(src, dst, mode)
	}
	return func() { copyBinaryFn = copyFileMode }
}
