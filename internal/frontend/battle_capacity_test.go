package frontend

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"
)

func TestBattleRenderSlotsSharedAcrossHandlers(t *testing.T) {
	slots := newBattleRenderBudget(1, 1)
	entered, finish := make(chan struct{}), make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		slots.wrap(func(http.ResponseWriter, *http.Request) {
			close(entered)
			<-finish
		})(httptest.NewRecorder(), httptest.NewRequest("GET", "/battle/1", nil))
	}()
	<-entered
	fragment := slots.wrap(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	try := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		fragment(w, httptest.NewRequest("GET", "/_fragments/battle/2/replay", nil))
		return w
	}
	blocked := try()
	close(finish)
	<-done
	if blocked.Code != http.StatusServiceUnavailable || blocked.Header().Get("Retry-After") == "" || blocked.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("busy fragment returned %d, headers %v", blocked.Code, blocked.Header())
	}
	if w := try(); w.Code != http.StatusNoContent {
		t.Fatalf("released slot returned %d", w.Code)
	}
}

func TestBattleDetectionWaitIsBoundedAndLeavesSavedSlotsFree(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := newBattleRenderBudget(2, 1)
		budget.detection <- struct{}{}
		budget.all <- struct{}{}
		handler := budget.wrap(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		})
		const detected = "/battle/42?killmail=42"
		run := func(ctx context.Context, path string) int {
			w := httptest.NewRecorder()
			handler(w, httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil))
			return w.Code
		}
		queue := func(ctx context.Context) <-chan int {
			done := make(chan int, 1)
			go func() { done <- run(ctx, detected) }()
			synctest.Wait()
			if len(budget.waiting) != 1 || len(budget.all) != 1 {
				t.Fatal("waiting request should hold only the waiting slot")
			}
			return done
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := queue(ctx)
		start := time.Now()
		if got := run(t.Context(), "/battle/43"); got != http.StatusNoContent {
			t.Fatalf("saved report returned %d while a detection was waiting", got)
		}
		if got := run(t.Context(), detected); got != http.StatusServiceUnavailable || time.Since(start) != 0 {
			t.Fatalf("additional detection returned %d after %s", got, time.Since(start))
		}
		cancel()
		if <-done != statusClientClosedRequest || len(budget.waiting) != 0 {
			t.Fatal("canceled waiter did not release its slot")
		}
		done = queue(t.Context())
		if <-done != http.StatusServiceUnavailable || time.Since(start) != battleDetectionWait {
			t.Fatal("waiting request exceeded its deadline")
		}
		done = queue(t.Context())
		time.Sleep(20 * time.Millisecond)
		<-budget.all
		<-budget.detection
		if <-done != http.StatusNoContent || len(budget.all)+len(budget.detection)+len(budget.waiting) != 0 {
			t.Fatal("waiting request did not use and release the available render slot")
		}
		if run(ctx, detected) != statusClientClosedRequest {
			t.Fatal("already canceled request should skip the available render slot")
		}
	})
}

func TestBattleDetectionLeavesRoomForSavedReports(t *testing.T) {
	budget := newBattleRenderBudget(2, 1)
	handler := budget.wrap(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	budget.detection <- struct{}{}
	budget.all <- struct{}{}
	for _, check := range []struct {
		path   string
		status int
	}{
		{"/battle/1?killmail=2", http.StatusServiceUnavailable},
		{"/battle/1/replay?at=55", http.StatusNoContent},
	} {
		w := httptest.NewRecorder()
		handler(w, httptest.NewRequest(http.MethodGet, check.path, nil))
		if w.Code != check.status {
			t.Errorf("%s returned %d, want %d", check.path, w.Code, check.status)
		}
	}
}
