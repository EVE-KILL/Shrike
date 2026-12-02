package frontend

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/eve-kill/shrike/internal/api"
	"github.com/eve-kill/shrike/internal/battle"
)

type battleReportFixture struct {
	report api.PreparedBattleReport
	losses []battle.ReportLoss
}

func (f battleReportFixture) KillmailBattleSummary(context.Context, int64) (api.DetectedBattleSummary, error) {
	return api.DetectedBattleSummary{Detail: f.report.Detail, Events: f.losses}, nil
}

func (f battleReportFixture) BattleReport(context.Context, int64) (api.PreparedBattleReport, error) {
	return f.report, nil
}

func (f battleReportFixture) BattleReportWithEvents(context.Context, int64) (api.PreparedBattleReport, error) {
	return f.report, nil
}

func (f battleReportFixture) BattleLosses(context.Context, int64, int64) ([]battle.ReportLoss, error) {
	return f.losses, nil
}

func TestPreparedBattleSummarySkipsReplayAndRespectsCacheScope(t *testing.T) {
	data := json.RawMessage(`{"battle_id":42,"solar_system_id":30000142,"solar_system_name":"Jita","start_time":"2026-04-06T16:00:00Z","end_time":"2026-04-06T16:03:00Z","teams":[{"team_index":0},{"team_index":1}]}`)
	handler := New(Options{
		Production:    true,
		BattleReports: battleReportFixture{report: api.PreparedBattleReport{Detail: data, Losses: battle.LossSummary{LossCount: 5}}},
		ConflictsAPI: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			t.Fatal("a prepared battle summary fetched the API")
		}),
	})
	for _, tc := range []struct{ url, cookie, want string }{
		{canonicalOrigin + "/battle/42", "", "s-maxage=900"},
		{canonicalOrigin + "/battle/42", "evelogin=example", "private, no-store"},
		{canonicalOrigin + "/battle/42?utm_source=share", "", "private, no-store"},
		{"https://board.example/battle/42", "", "private, no-store"},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, tc.url, nil)
		r.Header.Set("Cookie", tc.cookie)
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Cache-Control"), tc.want) {
			t.Fatalf("%s rendered %d with cache policy %q", tc.url, w.Code, w.Header().Get("Cache-Control"))
		}
	}
}

func TestBattleTabsUseNonSpatialLosses(t *testing.T) {
	detail := json.RawMessage(`{"solar_system_id":30000142,"solar_system_name":"Jita","start_time":"2026-04-06T16:00:00Z","end_time":"2026-04-06T16:03:00Z","teams":[{"team_index":0},{"team_index":1}],"team_entities":[{"corps":[1]},{"corps":[2]}]}`)
	losses := []battle.ReportLoss{
		{ID: 42, Time: "2026-04-06T16:01:00Z", CorpID: 1, GroupID: 30, ShipName: "Avatar", Value: 1e11},
		{ID: 43, Time: "2026-04-06T16:02:00Z", CorpID: 2, GroupID: 659, ShipName: "Aeon", Value: 1e11},
	}
	handler := New(Options{
		Production: true,
		BattleReports: battleReportFixture{
			report: api.PreparedBattleReport{Detail: detail, Events: losses},
			losses: losses,
		},
		ConflictsAPI: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/battle/killmail/99":
				_, _ = w.Write(detail)
			case "/api/battle/killmail/99/killlist", "/api/battle/42/killlist":
				if r.URL.Query().Get("side") != "0" {
					t.Error("kill feed did not receive the side filter")
				}
				_ = json.NewEncoder(w).Encode(api.KilllistPage{})
			default:
				t.Errorf("unexpected API call %s", r.URL.Path)
				http.NotFound(w, r)
			}
		}),
	})
	for _, path := range []string{
		"/battle/42/kills?side=0", "/battle/42/kills?killmail=99&side=0",
		"/battle/42/timeline?side=0", "/battle/42/timeline?killmail=99&side=0",
	} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, canonicalOrigin+path, nil))
		body := w.Body.String()
		if w.Code != 200 || strings.Contains(body, "Unable to load battle losses") || strings.Contains(body, "Aeon") {
			t.Errorf("%s did not render the filtered loss explorer, status %d", path, w.Code)
		}
		if strings.Contains(path, "/timeline") && !strings.Contains(body, "Avatar") {
			t.Errorf("%s omitted the selected loss", path)
		}
		saved := !strings.Contains(path, "killmail=")
		for _, marker := range []string{`id="comment-input-template"`, "/comment-thread.css", "/comment-input.css"} {
			if present := strings.Contains(body, marker); present != saved {
				t.Errorf("%s: comment asset %q present=%v, want %v", path, marker, present, saved)
			}
		}
	}
}

func TestBattleDetailRoutesFragmentsAndKillmailRedirect(t *testing.T) {
	data := battleDetailData{BattleID: 42, SystemID: 30000142, SystemName: "Jita", Start: "2026-04-06T16:00:00Z", End: "2026-04-06T16:03:00Z", Minutes: 3, Teams: []battleTeam{{Index: 0}, {Index: 1}}, Sides: []battleSide{{Corps: []int64{1}}, {Corps: []int64{2}}}}
	var lastQuery url.Values
	handler := New(Options{Production: true, ConflictsAPI: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "eve-kill.com" || r.Header.Get("Cookie") != "session=test" {
			t.Errorf("scope lost: host=%q", r.Host)
		}
		switch r.URL.Path {
		case "/api/battle/42":
			json.NewEncoder(w).Encode(data)
		case "/api/battle/42/replay":
			json.NewEncoder(w).Encode(battleReplayData{Kills: []battleReplayKill{}})
		case "/api/battle/42/killlist":
			lastQuery = r.URL.Query()
			json.NewEncoder(w).Encode(api.KilllistPage{HasMore: true, Cursor: battleInt64(123)})
		case "/api/battle/42/composition":
			json.NewEncoder(w).Encode(battleCompositionData{Teams: []battleCompositionTeam{{Index: 0}, {Index: 1}}})
		case "/api/battle/42/intel":
			json.NewEncoder(w).Encode(battleIntelData{Teams: []battleIntelTeam{{Index: 0}, {Index: 1}}})
		case "/api/battle/killmail/99":
			json.NewEncoder(w).Encode(map[string]any{"redirect": "/api/battle/42", "battle_id": 42})
		default:
			http.NotFound(w, r)
		}
	})})
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", canonicalOrigin+path, nil)
		r.Header.Set("Cookie", "session=test")
		handler.ServeHTTP(w, r)
		return w
	}
	for _, tab := range []string{"", "summary", "kills", "timeline", "replay", "composition", "intel", "comments"} {
		path := "/battle/42"
		if tab != "" {
			path += "/" + tab
		}
		w := get(path)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "Battle in Jita") || !strings.Contains(w.Body.String(), `href="https://eve-kill.com/battle/42"`) {
			t.Errorf("%s status=%d", path, w.Code)
		}
	}
	fragment := get("/_fragments/battle/42/comments")
	if fragment.Code != 200 || strings.Contains(fragment.Body.String(), "hero-surface") || !strings.Contains(fragment.Body.String(), `data-target-type="7" data-target-id="42"`) {
		t.Fatalf("comments fragment status=%d", fragment.Code)
	}
	feed := get("/_fragments/battle/42/killfeed?page=2&limit=10&after=123&side=1&group=30&minIsk=100000000&from=1775491200000&to=1775491260000")
	if feed.Code != 200 || !strings.Contains(feed.Body.String(), `data-page="2"`) || !strings.Contains(feed.Body.String(), `data-limit="10"`) {
		t.Fatalf("killfeed status=%d", feed.Code)
	}
	for key, want := range map[string]string{"side": "1", "group": "30", "minIsk": "100000000", "from": "1775491200000", "to": "1775491260000", "after": "123", "limit": "10"} {
		if lastQuery.Get(key) != want {
			t.Errorf("%s=%q want %q", key, lastQuery.Get(key), want)
		}
	}
	redirect := get("/battle/1?killmail=99")
	if redirect.Code != 302 || redirect.Header().Get("Location") != "/battle/42" {
		t.Fatalf("saved redirect status=%d location=%q", redirect.Code, redirect.Header().Get("Location"))
	}
	failed := get("/battle/1?killmail=100")
	if failed.Code != 200 || !strings.Contains(failed.Body.String(), "Could not generate a battle report") || !strings.Contains(failed.Body.String(), `href="/kill/100"`) {
		t.Fatalf("generated failure status=%d", failed.Code)
	}
	for _, path := range []string{"/battle/0", "/battle/2147483648", "/battle/42/other", "/battle/42/comments?killmail=99", "/battle/404"} {
		if got := get(path); got.Code != 404 {
			t.Errorf("%s status=%d", path, got.Code)
		}
	}
	for _, path := range []string{"/_fragments/battle/42/killfeed?page=2", "/_fragments/battle/42/killfeed?limit=500", "/_fragments/battle/42/killfeed?after=-1"} {
		if got := get(path); got.Code != 400 {
			t.Errorf("%s status=%d", path, got.Code)
		}
	}
}
func battleInt64(n int64) *int64 { return &n }

func TestBattleLossWindowsIncludeFinalBoundaryAndKeepQuietIntervals(t *testing.T) {
	start := "2026-04-06T16:00:00Z"
	end := "2026-04-06T16:03:00Z"
	v := battleDetailView{Data: battleDetailData{Start: start, End: end, Sides: []battleSide{{Corps: []int64{1}, Alliances: []int64{10}}, {Corps: []int64{2}, Alliances: []int64{20}}}}, Replay: battleReplayData{Kills: []battleReplayKill{{ID: 1, Time: start, CorpID: 1, AllianceID: 20, GroupID: 30, Value: 1e11}, {ID: 2, Time: "2026-04-06T16:01:00Z", CorpID: 3, GroupID: 29, Value: 10000}, {ID: 3, Time: end, CorpID: 2, GroupID: 659, Value: 1e11}}}}
	buildBattleLosses(&v, v.Replay.Kills)
	if len(v.Bins) != 3 || v.Bins[1].Sides[2].Count != 1 || v.Bins[1].Sides[1].Count != 0 || v.Bins[2].Big != 1 || v.Bins[2].End != battleTimeMS(end)+1 {
		t.Fatalf("unexpected boundary bins: %+v", v.Bins)
	}
	if v.Bins[0].Sides[0].Count != 1 {
		t.Error("explicit corporation must win over alliance side")
	}
	filtered := battleDetailView{Data: v.Data, Replay: v.Replay, Filter: battleLossFilter{From: &v.Bins[2].Start, To: &v.Bins[2].End}}
	buildBattleLosses(&filtered, filtered.Replay.Kills)
	if len(filtered.Filtered) != 1 || filtered.Filtered[0].ID != 3 {
		t.Fatalf("final interval losses %+v", filtered.Filtered)
	}
	quiet := battleDetailView{Data: v.Data, Replay: battleReplayData{Kills: v.Replay.Kills[:1]}}
	buildBattleLosses(&quiet, quiet.Replay.Kills)
	if quiet.Bins[1].Count != 0 {
		t.Error("quiet interval disappeared")
	}
}
func TestBattleLinksPreserveGenerationAndFiltersWithoutMutatingQuery(t *testing.T) {
	v := battleDetailView{ID: 1, Query: url.Values{"killmail": {"99"}, "side": {"1"}, "from": {"100"}}}
	before := v.Query.Encode()
	link := v.path("kills", url.Values{"group": {"30"}, "from": nil})
	u, _ := url.Parse(link)
	if u.Path != "/battle/1/kills" || u.Query().Get("killmail") != "99" || u.Query().Get("side") != "1" || u.Query().Has("from") || !reflect.DeepEqual(before, v.Query.Encode()) {
		t.Fatalf("link %s query %s", link, v.Query.Encode())
	}
}

type detectedSummaryFixture struct {
	battleReportFixture
	report    api.DetectedBattleSummary
	err       error
	seeds     []int64
	lossReads int
}

func (f *detectedSummaryFixture) KillmailBattleSummary(_ context.Context, seed int64) (api.DetectedBattleSummary, error) {
	f.seeds = append(f.seeds, seed)
	return f.report, f.err
}

func (f *detectedSummaryFixture) BattleLosses(context.Context, int64, int64) ([]battle.ReportLoss, error) {
	f.lossReads++
	return nil, errors.New("loss data unavailable")
}

func TestDetectedBattleEncodingKeepsReportsPrivate(t *testing.T) {
	detail := json.RawMessage(`{"solar_system_name":"Fixture","teams":[{},{}]}`)
	f := &detectedSummaryFixture{report: api.DetectedBattleSummary{Detail: detail}}
	handler := New(Options{Production: true, BattleReports: f, ConflictsAPI: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/battle/killmail/42" {
			_, _ = w.Write(detail)
			return
		}
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	})})
	for _, tc := range []struct {
		path, header, value string
		encoded             bool
	}{
		{"/battle/42?killmail=42", "", "", true},
		{"/battle/42?killmail=42", "Cookie", "theme=dark", false},
		{"/battle/42?killmail=42", "Authorization", "Bearer fixture", false},
		{"/battle/42?killmail=42", "Cache-Control", "no-transform", false},
		{"/battle/42?killmail=42", "Range", "bytes=0-100", false},
		{"/battle/42?killmail=42&side=0", "", "", false},
		{"/battle/42?killmail=42&killmail=42", "", "", false},
		{"/battle/42?killmail=99", "", "", false},
		{"/battle/042?killmail=42", "", "", false},
		{"/battle/42/summary?killmail=42", "", "", false},
		{"/battle/42?killmail=%34%32", "", "", false},
		{"/battle/42/intel?killmail=42", "", "", false}, // Tab data unavailable.
	} {
		r := httptest.NewRequest(http.MethodGet, canonicalOrigin+tc.path, nil)
		r.Header.Set("Accept-Encoding", "gzip")
		if tc.header != "" {
			r.Header.Set(tc.header, tc.value)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK || (w.Header().Get("Content-Encoding") == "gzip") != tc.encoded ||
			!headerHasDirective(w.Header().Values("Cache-Control"), "private") || !headerHasDirective(w.Header().Values("Cache-Control"), "no-store") {
			t.Errorf("%s %s: status=%d encoding=%q cache=%q", tc.path, tc.header, w.Code, w.Header().Get("Content-Encoding"), w.Header().Get("Cache-Control"))
		}
	}
	f.err = errors.New("detail unavailable")
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, canonicalOrigin+"/battle/99?killmail=99", nil)
	r.Header.Set("Accept-Encoding", "gzip")
	handler.ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "" || !strings.Contains(w.Body.String(), "Could not generate a battle report") {
		t.Error("unavailable report should render the unencoded failure page")
	}
}

func TestDetectedSummaryReadsFightOnceAndPreservesFiltersAndFallback(t *testing.T) {
	detail := json.RawMessage(`{"start_time":"2026-04-06T16:00:00Z","end_time":"2026-04-06T16:05:00Z","solar_system_name":"Fixture System","teams":[{},{}],"team_entities":[{"corps":[10]},{"corps":[20]}]}`)
	f := &detectedSummaryFixture{report: api.DetectedBattleSummary{Detail: detail, Events: []battle.ReportLoss{
		{ID: 1, Time: "2026-04-06T16:01:00Z", CorpID: 10, GroupID: 25, Value: 200, ShipName: "Matched ship"},
		{ID: 2, Time: "2026-04-06T16:01:30Z", CorpID: 20, GroupID: 25, Value: 300, ShipName: "Other side"},
	}}}
	detailReads := 0
	h := New(Options{BattleReports: f, ConflictsAPI: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		detailReads++
		if r.URL.Path != "/api/battle/killmail/99" {
			t.Fatal(r.URL.Path)
		}
		_, _ = w.Write(detail)
	})})
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, canonicalOrigin+path, nil))
		return w
	}
	for _, path := range []string{"/battle/42", "/_fragments/battle/42/summary"} {
		w := get(path + "?killmail=99&side=0&group=25&minIsk=100&from=1775491200000&to=1775491500000")
		if w.Code != 200 || !strings.Contains(w.Body.String(), "Matched ship") || strings.Contains(w.Body.String(), "Other side") {
			t.Fatalf("%s filtered content mismatch (HTTP %d)", path, w.Code)
		}
	}
	f.report = api.DetectedBattleSummary{RedirectID: 123}
	w := get("/battle/42?killmail=99&side=0")
	if w.Code != 302 || w.Header().Get("Location") != "/battle/123?side=0" {
		t.Fatalf("saved redirect %d %q", w.Code, w.Header().Get("Location"))
	}
	f.err = pageStatusError(http.StatusNotFound)
	if w := get("/battle/42?killmail=99"); w.Code != 200 || !strings.Contains(w.Body.String(), "Could not generate a battle report from this killmail") {
		t.Fatalf("missing seed page: %d", w.Code)
	}
	if !reflect.DeepEqual(f.seeds, []int64{99, 99, 99, 99}) || f.lossReads != 0 || detailReads != 0 {
		t.Fatalf("duplicated summary reads: %v, %d, %d", f.seeds, f.lossReads, detailReads)
	}
	f.err = errors.New("temporary lookup failure")
	w = get("/battle/42?killmail=99")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Unable to load battle losses.") || f.lossReads != 1 || detailReads != 1 {
		t.Fatalf("partial failure lost the independent detail path: %d", w.Code)
	}
}

func TestBattleMetadataLinksToTheRequestedFight(t *testing.T) {
	site := New(Options{Production: true, ConflictsAPI: http.NotFoundHandler(), BattleReports: battleReportFixture{
		report: api.PreparedBattleReport{Detail: json.RawMessage(`{"battle_id":42,"solar_system_id":30000142,"solar_system_name":"Jita","start_time":"2026-04-06T16:00:00Z","end_time":"2026-04-06T16:03:00Z","teams":[{"team_index":0},{"team_index":1}]}`)},
	}})
	for _, tc := range []struct {
		path, canonical, robots string
	}{
		{"/battle/42?at=123&killmail=99", "/battle/42?killmail=99", "noindex, nofollow"},
		{"/battle/42?utm_source=shared", "/battle/42", "index, follow"},
	} {
		w := httptest.NewRecorder()
		site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, canonicalOrigin+tc.path, nil))
		want := canonicalOrigin + tc.canonical
		html := w.Body.String()
		if w.Code != 200 || w.Header().Get("X-Robots-Tag") != tc.robots ||
			!strings.Contains(html, `rel="canonical" href="`+want+`"`) ||
			!strings.Contains(html, `property="og:url" content="`+want+`"`) ||
			!strings.Contains(html, `"url":"`+want+`"`) {
			t.Errorf("%s returned %d and robots %q; expected all three metadata URLs to be %s", tc.path, w.Code, w.Header().Get("X-Robots-Tag"), want)
		}
	}
}
