package httpapi

import (
	"errors"
	"net/http"
	"time"

	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/squelch/squelch/services/api/internal/auth"
	"github.com/squelch/squelch/services/api/internal/problem"
	"github.com/squelch/squelch/services/api/internal/store"
)

var mEventViews = prometheus.NewCounterVec(prometheus.CounterOpts{Name: "event_views_total",
	Help: "Event detail views by result (counted, duplicate, uncounted)."}, []string{"result"})

// EventMetrics returns the event collectors for registration.
func EventMetrics() []prometheus.Collector { return []prometheus.Collector{mEventViews} }

const viewDedupeTTL = 25 * time.Hour

// GetEventsEventId returns a published event and counts the view once per user per event per
// UTC day (Redis SETNX). A Redis failure leaves the view uncounted; the read still succeeds.
func (s *Server) GetEventsEventId(w http.ResponseWriter, r *http.Request, eventID openapi_types.UUID) {
	ctx := r.Context()
	ev, err := s.d.Store.PublishedEvent(ctx, eventID.String())
	if errors.Is(err, store.ErrNotFound) {
		problem.Write(w, http.StatusNotFound, problem.NotFound, "no such event")
		return
	}
	if err != nil {
		s.internalError(w, r, err)
		return
	}
	count := true
	if s.d.Redis != nil {
		key := "ev:view:" + eventID.String() + ":" + auth.FromContext(ctx).UserID() + ":" + s.d.Now().UTC().Format("20060102")
		ok, err := s.d.Redis.SetNX(ctx, key, 1, viewDedupeTTL).Result()
		switch {
		case err != nil:
			s.d.Log.Warn("view dedupe unavailable; not counting", "err", err)
			mEventViews.WithLabelValues("uncounted").Inc()
			count = false
		case !ok:
			mEventViews.WithLabelValues("duplicate").Inc()
			count = false
		}
	}
	if count {
		if n, err := s.d.Store.IncrementEventViews(ctx, eventID.String()); err == nil {
			v := int(n)
			ev.ViewCount = &v
			mEventViews.WithLabelValues("counted").Inc()
		} else if !errors.Is(err, store.ErrNotFound) {
			s.d.Log.Warn("view count failed", "err", err)
		}
	}
	writeJSON(w, http.StatusOK, ev)
}
