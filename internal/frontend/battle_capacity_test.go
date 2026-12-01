package frontend

import (
	"net/http"
	"net/http/httptest"
	"testing"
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
