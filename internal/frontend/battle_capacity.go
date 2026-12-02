package frontend

import (
	"context"
	"net/http"
	"time"

	"github.com/eve-kill/shrike/internal/telemetry"
)

const battleDetectionWait = 75 * time.Millisecond
const statusClientClosedRequest = 499

type battleRenderBudget struct {
	all, detection, waiting chan struct{}
}

func newBattleRenderBudget(total, detection int) battleRenderBudget {
	return battleRenderBudget{all: make(chan struct{}, total), detection: make(chan struct{}, detection), waiting: make(chan struct{}, 1)}
}

func battleRenderBusy(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Retry-After", "2")
	http.Error(w, "Battle reports are busy. Please retry shortly.", http.StatusServiceUnavailable)
}

// Allow one detected request to wait briefly for an active render to finish.
// The waiter holds neither a render slot nor a database connection.
func (budget battleRenderBudget) takeDetection(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	select {
	case budget.detection <- struct{}{}:
		return true
	default:
	}
	select {
	case budget.waiting <- struct{}{}:
		defer func() { <-budget.waiting }()
	default:
		return false
	}
	start := time.Now()
	defer func() { telemetry.RecordBattleRenderWait(ctx, time.Since(start)) }()
	timer := time.NewTimer(battleDetectionWait)
	defer timer.Stop()
	select {
	case budget.detection <- struct{}{}:
		if ctx.Err() != nil || time.Since(start) >= battleDetectionWait {
			<-budget.detection
			return false
		}
		return true
	case <-ctx.Done():
	case <-timer.C:
	}
	return false
}

func (budget battleRenderBudget) wrap(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Leave room for saved reports while unrelated killmails are being
		// resolved. Both kinds still count toward the total render limit.
		if r.URL.Query().Get("killmail") != "" {
			if !budget.takeDetection(r.Context()) {
				if r.Context().Err() != nil {
					// The client has left. Distinguish cancellation from saturation in access logs.
					w.Header().Set("Cache-Control", "private, no-store")
					w.WriteHeader(statusClientClosedRequest)
					return
				}
				battleRenderBusy(w)
				return
			}
			defer func() { <-budget.detection }()
		}
		select {
		case budget.all <- struct{}{}:
			defer func() { <-budget.all }()
			next(w, r)
		default:
			battleRenderBusy(w)
		}
	}
}
