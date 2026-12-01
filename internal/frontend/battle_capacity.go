package frontend

import "net/http"

type battleRenderBudget struct {
	all, detection chan struct{}
}

func newBattleRenderBudget(total, detection int) battleRenderBudget {
	return battleRenderBudget{all: make(chan struct{}, total), detection: make(chan struct{}, detection)}
}

func battleRenderBusy(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Retry-After", "2")
	http.Error(w, "Battle reports are busy. Please retry shortly.", http.StatusServiceUnavailable)
}

func (budget battleRenderBudget) wrap(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Leave room for saved reports while unrelated killmails are being
		// resolved. Both kinds still count toward the total render limit.
		if r.URL.Query().Get("killmail") != "" {
			select {
			case budget.detection <- struct{}{}:
				defer func() { <-budget.detection }()
			default:
				battleRenderBusy(w)
				return
			}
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
