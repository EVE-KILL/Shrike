package frontend

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/eve-kill/shrike/internal/api"
	"github.com/eve-kill/shrike/internal/battle"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

func BenchmarkBattleCompositionInitialRows(b *testing.B) {
	team := battleCompositionTeam{Individuals: make([]battlePilot, 12000)}
	for i := range team.Individuals {
		team.Individuals[i] = battlePilot{CharacterID: int64(i), CharacterName: fmt.Sprintf("Pilot %d", i%907), GroupID: int64(i % 13), Rank: i % 7, Lost: float64((i * 37) % 101), Damage: float64(i % 11)}
	}
	b.ReportAllocs()
	for b.Loop() {
		_ = battleCompositionInitialRows(team, nil)
	}
}

func BenchmarkBattleTimelineLink(b *testing.B) {
	view := battleDetailView{ID: 42, Query: url.Values{"killmail": {"99"}, "side": {"0"}, "group": {"30"}, "tag": {"a", "b"}}}
	overrides := url.Values{"from": {"1234567890"}, "to": {"1234567899"}}
	b.ReportAllocs()
	for b.Loop() {
		_ = view.path("timeline", overrides)
	}
}

func TestBattleCompositionWindowKeepsFullCountAndStableOrder(t *testing.T) {
	names := []string{"Zed", "Ás", "As", "Ås", "A\u0301s", "As"}
	team := battleCompositionTeam{Individuals: make([]battlePilot, 4321)}
	for i := range team.Individuals {
		team.Individuals[i] = battlePilot{CharacterID: int64(i + 1), Rank: (i / 9) % 3, Lost: float64(i % 7), Damage: float64(i % 5), CharacterName: names[i%len(names)], GroupID: int64(i % 3)}
	}
	for _, group := range []*int64{nil, battleInt64(0), battleInt64(2), battleInt64(100)} {
		names := collate.New(language.English)
		var all []int
		for i, p := range team.Individuals {
			if group == nil || *group == 0 || p.GroupID == *group {
				all = append(all, i)
			}
		}
		sort.SliceStable(all, func(i, j int) bool {
			a, b := team.Individuals[all[i]], team.Individuals[all[j]]
			if a.Rank != b.Rank {
				return a.Rank > b.Rank
			}
			if a.Lost != b.Lost {
				return a.Lost > b.Lost
			}
			if a.Damage != b.Damage {
				return a.Damage > b.Damage
			}
			return names.CompareString(a.CharacterName, b.CharacterName) < 0
		})
		got := battleCompositionInitialRows(team, group)
		if got.Total != len(all) || !slices.Equal(got.Rows, all[:min(len(all), 500)]) {
			t.Fatal("initial composition count or visible order changed")
		}
	}
}

func TestBattleReplayFiltersAndWire(t *testing.T) {
	start := "2026-04-06T16:00:00Z"
	zero := 0.0
	position := -13245451675.002543
	original := []battleReplayKill{
		{ID: 1, Time: start, SystemID: 3, SystemName: "Jita", X: &zero, Y: &position, VictimName: "<pilot>", CorpID: 11, AllianceID: 23, ShipName: "Nidhoggur", ShipID: 4, GroupID: 7, GroupName: "Carrier", Value: 1234.56},
		{ID: 2, Time: "bad", CorpID: 12},
		{ID: 3, Time: "2026-04-06T16:00:01Z", SystemID: 4, CorpID: 12, GroupID: 7, Value: 10},
		{ID: 4, Time: "2026-04-06T16:00:02Z", SystemID: 3, GroupID: 0, Value: 0},
	}
	data := battleDetailData{Start: start, End: "2026-04-06T16:01:00Z", Sides: []battleSide{{Corps: []int64{11}}, {Corps: []int64{12}, Alliances: []int64{23}}}}
	for _, filter := range []battleLossFilter{{}, {Side: battleInt64(0), From: battleInt64(battleTimeMS(start)), To: battleInt64(battleTimeMS(start) + 1000), Group: battleInt64(7), MinISK: 100}, {Side: battleInt64(-1)}, {Side: battleInt64(5)}} {
		v := battleDetailView{Data: data, Filter: filter, Replay: battleReplayData{Kills: slices.Clone(original)}}
		v.filterReplayLosses()
		summary := battle.SummarizeLosses(data.Start, data.End, data.Sides, original, filter)
		if !slices.Equal(v.Filtered, summary.Filtered) {
			t.Fatalf("filter mismatch: got %+v expected %+v", v.Filtered, summary.Filtered)
		}
	}
	v := battleDetailView{Data: data, Replay: battleReplayData{Kills: slices.Clone(original)}, Query: url.Values{"at": {strconv.FormatInt(battleTimeMS(start)+1000, 10)}, "kill": {"3"}}}
	v.filterReplayLosses()
	state := battleInitialReplay(v)
	if state.Occurred != 1 || state.ISK != 1234.56 || state.SystemKills != 2 || state.SystemID != 3 || state.Selected != 3 || len(state.Systems) != 2 {
		t.Fatalf("unexpected replay start: %+v", state)
	}
	wire, err := json.Marshal(battleReplayPayload(v, state))
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Format int
		Kills  []map[string]any
	}
	if err := json.Unmarshal(wire, &decoded); err != nil {
		t.Fatal(err)
	}
	first := map[string]any{"i": float64(1), "t": start, "s": float64(3), "n": "Jita", "x": float64(0), "y": position, "p": "<pilot>", "c": float64(11), "a": float64(23), "h": "Nidhoggur", "v": float64(4), "g": float64(7), "b": "Carrier", "l": 1234.56}
	if decoded.Format != 2 || len(decoded.Kills) != 3 || !reflect.DeepEqual(decoded.Kills[0], first) {
		t.Fatalf("unexpected replay wire: %s", wire)
	}
}

func BenchmarkBattleReplayPreparation(b *testing.B) {
	kills := make([]battleReplayKill, 12000)
	for i := range kills {
		kills[i] = battleReplayKill{ID: int64(i + 1), Time: "2026-04-06T16:00:00Z", SystemID: 3, CorpID: int64(1 + i%19), GroupID: int64(1 + i%31), Value: float64((i * 37) % 451)}
	}
	v := battleDetailView{Data: battleDetailData{Start: "2026-04-06T16:00:00Z", End: "2026-04-06T16:05:00Z", Sides: []battleSide{{Corps: []int64{1, 2, 3}}, {Corps: []int64{4, 5, 6}}}}, Replay: battleReplayData{Kills: kills}}
	b.Run("loss-summary", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			buildBattleLosses(&v, kills)
		}
	})
	b.Run("replay-filter", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			v.filterReplayLosses()
		}
	})
}

type battleDetailReaderFixture struct {
	battleReportFixture
	detail      json.RawMessage
	detailCalls int
}

func (f *battleDetailReaderFixture) BattleReportDetail(context.Context, int64) (json.RawMessage, error) {
	f.detailCalls++
	return f.detail, nil
}

func TestSavedBattleTabReadersAndCacheScope(t *testing.T) {
	detail := json.RawMessage(`{"battle_id":42,"solar_system_id":3,"solar_system_name":"Jita","start_time":"2020-04-06T16:00:00Z","end_time":"2020-04-06T16:02:00Z","teams":[{},{}],"team_entities":[{"corps":[11]},{}]}`)
	f := &battleDetailReaderFixture{battleReportFixture: battleReportFixture{report: api.PreparedBattleReport{Detail: detail}}, detail: detail}
	fail := false
	h := New(Options{Production: true, BattleReports: f, ConflictsAPI: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		switch r.URL.Path {
		case "/api/battle/42/replay", "/api/battle/42/killlist", "/api/battle/42/composition", "/api/battle/42/intel":
			_, _ = w.Write([]byte(`{}`))
		default:
			t.Fatalf("unexpected API read %q", r.URL.Path)
		}
	})})
	for _, tc := range []struct {
		path, cookie, auth, scope string
		detailCalls               int
	}{
		{"/battle/42", "", "", "s-maxage=900", 0}, {"/battle/42/kills", "", "", "s-maxage=900", 0}, {"/battle/42/timeline", "", "", "s-maxage=900", 0},
		{"/battle/42/intel", "", "", "s-maxage=300", 1}, {"/battle/42/composition", "", "", "s-maxage=900", 1}, {"/battle/42/replay", "", "", "s-maxage=900", 1}, {"/battle/42/comments", "", "", "s-maxage=60", 1},
		{"/battle/42/replay?at=123&kill=123", "", "", "private, no-store", 1}, {"/battle/42/replay?side=0", "", "", "private, no-store", 1}, {"/battle/42/intel?", "", "", "private, no-store", 1},
		{"/battle/42/comments", "session=x", "", "private, no-store", 1}, {"/battle/42/composition", "", "Bearer abc", "private, no-store", 1},
	} {
		f.detailCalls = 0
		r := httptest.NewRequest(http.MethodGet, canonicalOrigin+tc.path, nil)
		r.Header.Set("Cookie", tc.cookie)
		r.Header.Set("Authorization", tc.auth)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), tc.scope) || f.detailCalls != tc.detailCalls || strings.Contains(w.Body.String(), "Unable to load") {
			t.Errorf("%s: status=%d cache=%q detail reads=%d", tc.path, w.Code, w.Header().Get("Cache-Control"), f.detailCalls)
		}
	}
	fail = true
	for _, tab := range []string{"kills", "replay", "intel", "composition"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, canonicalOrigin+"/battle/42/"+tab, nil))
		if w.Code != 200 || w.Header().Get("Cache-Control") != "private, no-store" || !strings.Contains(w.Body.String(), "Unable to load") {
			t.Errorf("%s error was not an uncached retry page", tab)
		}
	}
}

func TestReplayFragmentWireNegotiation(t *testing.T) {
	f := &battleDetailReaderFixture{detail: json.RawMessage(`{"battle_id":42,"start_time":"2020-04-06T16:00:00Z","end_time":"2020-04-06T16:02:00Z","teams":[{},{}],"team_entities":[{}]}`)}
	h := New(Options{Production: true, BattleReports: f, ConflictsAPI: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/battle/42/replay" {
			t.Fatal(r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"kills":[{"killmail_id":123,"killmail_time":"2020-04-06T16:00:30Z","ship_group_id":7}]}`))
	})})
	for _, tc := range []struct{ path, key string }{
		{"/_fragments/battle/42/replay?group=7", `"killmail_id":123`},
		{"/_fragments/battle/42/replay?group=7&wire=2", `"i":123`},
		{"/battle/42/replay?group=7", `"i":123`},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, canonicalOrigin+tc.path, nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), tc.key) || strings.Contains(w.Body.String(), "wire=2") {
			t.Errorf("%s replay wire or navigation mismatch", tc.path)
		}
	}
}

func TestCompositionDefersOnlyLargeNegotiatedRosters(t *testing.T) {
	detail := json.RawMessage(`{"teams":[{},{}],"start_time":"2020-04-06T16:00:00Z","end_time":"2020-04-06T16:02:00Z"}`)
	roster := battleCompositionData{Teams: make([]battleCompositionTeam, 2)}
	for i := range roster.Teams {
		team := &roster.Teams[i]
		team.Groups = []battleShipAggregate{{GroupID: 7, Name: "Carrier"}, {GroupID: 8, Name: "Cruiser"}}
		for j := range 650 {
			group := int64(7)
			if j >= 620 {
				group = 8
			}
			team.Individuals = append(team.Individuals, battlePilot{CharacterID: int64(1 + i*650 + j), CharacterName: fmt.Sprintf("Pilot %d-%03d", i, j), GroupID: group, Rank: 650 - j})
		}
	}
	all, err := json.Marshal(roster)
	if err != nil {
		t.Fatal(err)
	}
	small := []byte(`{"teams":[{"individuals":[{"character_id":1,"character_name":"Small roster"}]},{}]}`)
	payload := all
	f := &battleDetailReaderFixture{detail: detail}
	apiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			t.Errorf("composition API received display filters: %s", r.URL)
		}
		switch r.URL.Path {
		case "/api/battle/killmail/91":
			_, _ = w.Write(detail)
		case "/api/battle/42/composition", "/api/battle/killmail/91/composition":
			_, _ = w.Write(payload)
		default:
			t.Fatalf("unexpected API read %q", r.URL.Path)
		}
	})
	h := New(Options{Production: true, BattleReports: f, ConflictsAPI: apiHandler})
	for _, tc := range []struct {
		path, endpoint string
		deferred       bool
	}{
		{"/battle/42/composition?group=7", "/api/battle/42/composition", true},
		{"/_fragments/battle/42/composition?group=7&wire=2", "/api/battle/42/composition", true},
		{"/_fragments/battle/42/composition?group=7", "/api/battle/42/composition", false},
		{"/battle/42/composition?killmail=91&group=7", "/api/battle/killmail/91/composition", true},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, canonicalOrigin+tc.path, nil))
		body := w.Body.String()
		if w.Code != 200 || strings.Contains(body, `id="battle-composition-data"`) == tc.deferred || strings.Contains(body, `data-battle-composition-url="`+tc.endpoint+`"`) != tc.deferred || strings.Contains(body, "data-battle-composition-feedback") != tc.deferred || strings.Contains(body, "wire=2") {
			t.Errorf("%s: wrong roster delivery mode", tc.path)
		}
		if strings.Count(body, `data-battle-initial-pilot-count="620"`) != 2 || strings.Count(body, "data-battle-pilot-link>Pilot ") != 1000 || !strings.Contains(body, "data-battle-pilot-link>Pilot 1-499<") || strings.Contains(body, "data-battle-pilot-link>Pilot 1-500<") {
			t.Errorf("%s: initial filtered composition window changed", tc.path)
		}
		// Deferred clients can request every row including pilots outside
		// both the initial 500-row window and the selected group.
		if tc.deferred {
			w := httptest.NewRecorder()
			apiHandler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, canonicalOrigin+tc.endpoint, nil))
			var complete battleCompositionData
			if err := json.Unmarshal(w.Body.Bytes(), &complete); err != nil || len(complete.Teams) != 2 || len(complete.Teams[1].Individuals) != 650 || complete.Teams[1].Individuals[649].GroupID != 8 {
				t.Fatalf("%s: incomplete full roster response", tc.path)
			}
		}
		if strings.Contains(body, `"character_name":"Pilot 1-649"`) == tc.deferred {
			t.Errorf("%s: full inline roster availability changed", tc.path)
		}
	}
	payload = small
	for _, path := range []string{"/battle/42/composition", "/_fragments/battle/42/composition?wire=2"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, canonicalOrigin+path, nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), `id="battle-composition-data"`) || strings.Contains(w.Body.String(), "data-battle-composition-url") {
			t.Errorf("%s: small roster should be inline", path)
		}
	}
}
