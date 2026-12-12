package web

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/mux"
)

// healthController registers the health check routes for the web server.
func (s *server) healthController(r *mux.Router) {
	r.HandleFunc("/livez", getLiveness)
	r.HandleFunc("/readyz", s.getReadiness)
}

func getLiveness(w http.ResponseWriter, _ *http.Request) {
	renderStatus(w, http.StatusOK)
}

// readinessTTL is how long the result of a database ping answers /readyz.
// The route is anonymous and has no request limit, so without this every
// request would take a database connection; probes need no fresher answer.
const readinessTTL = time.Second

// readiness caches the last database ping. The zero value is ready to use.
type readiness struct {
	mu  sync.Mutex
	at  time.Time
	err error
	// now returns the current time; nil means time.Now.
	now func() time.Time
}

// check returns the result of a ping no older than readinessTTL, pinging with
// ping when there is none. Callers wait on one another, so concurrent
// requests share a single ping. A ping cut short by the caller's context says
// nothing about the database and is not kept.
func (c *readiness) check(ctx context.Context, ping func(context.Context) error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now
	if c.now != nil {
		now = c.now
	}
	if !c.at.IsZero() && now().Sub(c.at) < readinessTTL {
		return c.err
	}
	err := ping(ctx)
	if ctx.Err() != nil {
		return err
	}
	c.at, c.err = now(), err
	return err
}

func (s *server) getReadiness(w http.ResponseWriter, r *http.Request) {
	if err := s.ready.check(r.Context(), s.dbx.PingContext); err != nil {
		s.requestLogger(r).Error("error getting db readiness", "err", err)
		renderStatus(w, http.StatusServiceUnavailable)
		return
	}

	renderStatus(w, http.StatusOK)
}
