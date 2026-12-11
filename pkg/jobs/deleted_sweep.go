package jobs

import (
	"context"
	"time"

	"charm.land/log/v2"
	"github.com/charmbracelet/soft-serve/pkg/backend"
)

// DeletedSweepSpec is the schedule of the deleted-sweep job: hourly.
const DeletedSweepSpec = "@every 1h"

// deletedSweepMinAge is how long after a repository's deletion the job
// leaves its directory alone, so the removal that is still running is not
// raced.
const deletedSweepMinAge = time.Hour

// DeletedSweep is the deleted-sweep job: it removes the directories that a
// repository deletion renamed aside and could not remove. Make one with
// NewDeletedSweep.
type DeletedSweep struct {
	be     *backend.Backend
	logger *log.Logger
}

// NewDeletedSweep returns the deleted-sweep job of be, logging to logger, or
// log.Default() when it is nil.
func NewDeletedSweep(be *backend.Backend, logger *log.Logger) *DeletedSweep {
	if logger == nil {
		logger = log.Default()
	}
	return &DeletedSweep{be: be, logger: logger.WithPrefix("jobs.deleted-sweep")}
}

// Run sweeps once.
func (s *DeletedSweep) Run(ctx context.Context) {
	n, err := s.be.SweepDeletedRepoDirs(ctx, time.Now().Add(-deletedSweepMinAge))
	if n > 0 {
		s.logger.Info("removed leftovers of deleted repositories", "count", n)
	}
	if err != nil {
		s.logger.Warn("error sweeping leftovers of deleted repositories", "err", err)
	}
}
