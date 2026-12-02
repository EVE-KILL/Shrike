package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eve-kill/shrike/internal/battle"
	"github.com/eve-kill/shrike/internal/testfixtures"
	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"
)

func TestPreparedBattleReportKeepsCanonicalIDAndRefreshesAtomically(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_battle_report_")
	if err := testfixtures.SeedBattleGenerator(ctx, pool); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	detected := battle.Detected{
		SolarSystemID: 30000142, RegionID: 10000002, Start: start,
		End: start.Add(40 * time.Minute), DurationMinutes: 40,
		Teams: [2]battle.Team{
			{Entries: []battle.TeamEntry{{CorporationID: 70111, AllianceID: 70121}}},
			{Entries: []battle.TeamEntry{{CorporationID: 70112, AllianceID: 70122}}},
		},
	}
	firstID, err := battle.Store(ctx, pool, &detected, nil)
	if err != nil {
		t.Fatal(err)
	}
	later := detected
	later.Start = start.Add(time.Hour)
	later.End = later.Start.Add(30 * time.Minute)
	later.DurationMinutes = 30
	laterID, err := battle.Store(ctx, pool, &later, nil)
	if err != nil {
		t.Fatal(err)
	}
	window, row, err := loadSavedConflictBattleWindow(ctx, pool, int32(firstID))
	if err != nil || window == nil {
		t.Fatalf("load original battle: %v", err)
	}
	detail, err := buildBattleDetail(ctx, Options{DB: pool}, *window, row, true)
	if err != nil {
		t.Fatal(err)
	}
	originalJSON, err := json.Marshal(normalizeJSON(detail))
	if err != nil {
		t.Fatal(err)
	}
	legacyReplay, err := loadBattleReplay(ctx, Options{DB: pool}, window)
	if err != nil {
		t.Fatal(err)
	}
	filteredKills := func(id int64, query url.Values) []KilllistRow {
		t.Helper()
		payload, err := battleKilllistHandler(Options{DB: pool}, false)(ctx, &legacyRequest{
			Params: map[string]string{"id": fmt.Sprint(id)}, Query: query,
		})
		if err != nil {
			t.Fatal(err)
		}
		list, err := decodeKilllistPayload(payload)
		if err != nil {
			t.Fatal(err)
		}
		return list.Kills
	}
	unfiltered := filteredKills(firstID, nil)
	if len(unfiltered) != 2 || unfiltered[0].KillmailID != 2000000002 || unfiltered[1].KillmailID != 2000000001 {
		t.Fatalf("unfiltered killfeed lost system membership or time ordering: %+v", unfiltered)
	}
	if next := filteredKills(firstID, url.Values{"after": {"2000000002"}}); len(next) != 1 || next[0].KillmailID != 2000000001 {
		t.Fatalf("wrong killfeed cursor page: %+v", next)
	}
	query := url.Values{
		"side": {"1"}, "group": {"25"}, "minIsk": {"150000000"},
		"from": {strconv.FormatInt(start.Add(10*time.Minute).UnixMilli(), 10)},
		"to":   {strconv.FormatInt(start.Add(40*time.Minute).UnixMilli(), 10)},
	}
	live := filteredKills(firstID, query)
	if len(live) != 1 || live[0].KillmailID != 2000000001 {
		t.Fatalf("live filtered losses = %+v", live)
	}

	reader := newCachedHomepageReader(pool, nil, nil, "")
	if raw, err := reader.BattleReportDetail(ctx, firstID); err != nil || raw != nil {
		t.Fatalf("unpublished detail: %q, err %v", raw, err)
	}
	if count, err := PrepareBattleReports(ctx, pool, firstID, laterID); err != nil || count != 2 {
		t.Fatalf("prepared %d reports: %v", count, err)
	}
	original, err := reader.BattleReport(ctx, firstID)
	if err != nil || original.Losses.LossCount != 2 || len(original.Losses.Filtered) != 0 {
		t.Fatalf("prepared summary = %+v, err = %v", original.Losses, err)
	}
	var oldShape, preparedShape map[string]any
	if err := json.Unmarshal(originalJSON, &oldShape); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(original.Detail, &preparedShape); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(oldShape, preparedShape) {
		t.Fatal("prepared report changed the public detail response")
	}
	preparedReplay, err := battleReplayHandler(Options{DB: pool}, false)(ctx, &legacyRequest{
		Params: map[string]string{"id": fmt.Sprint(firstID)},
	})
	if err != nil {
		t.Fatal(err)
	}
	oldReplayJSON, err := json.Marshal(normalizeJSON(legacyReplay.Body))
	if err != nil {
		t.Fatal(err)
	}
	newReplayJSON, err := json.Marshal(normalizeJSON(preparedReplay.Body))
	if err != nil {
		t.Fatal(err)
	}
	var oldReplay, newReplay map[string]any
	if err := json.Unmarshal(oldReplayJSON, &oldReplay); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(newReplayJSON, &newReplay); err != nil || !reflect.DeepEqual(oldReplay, newReplay) {
		t.Fatalf("prepared replay changed the response: %v", err)
	}
	if prepared := filteredKills(firstID, query); !reflect.DeepEqual(live, prepared) {
		t.Fatalf("prepared filtered losses changed the response: %+v", prepared)
	}
	if id, err := battle.Store(ctx, pool, &detected, nil); err != nil || id != firstID {
		t.Fatalf("identical re-detection returned ID %d, want %d, err = %v", id, firstID, err)
	}
	if count, err := PrepareBattleReports(ctx, pool, firstID, laterID); err != nil || count != 0 {
		t.Fatalf("identical re-detection queued %d reports: %v", count, err)
	}

	detected.End = later.End
	detected.DurationMinutes = 90
	reusedID, err := battle.Store(ctx, pool, &detected, nil)
	if err != nil || reusedID != firstID {
		t.Fatalf("re-detection returned ID %d, want %d, err = %v", reusedID, firstID, err)
	}
	stale, err := reader.BattleReport(ctx, laterID)
	if err != nil || stale.Losses.LossCount != 2 {
		t.Fatalf("merged link could not read the existing snapshot: %+v, %v", stale.Losses, err)
	}
	if raw, err := reader.BattleReportDetail(ctx, laterID); err != nil || string(raw) != string(stale.Detail) {
		t.Fatalf("detail-only alias missed the published snapshot, err %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO killmails (killmail_id, killmail_hash, killmail_time,
		solar_system_id, region_id, victim_corporation_id, victim_alliance_id,
		victim_ship_type_id, victim_ship_group_id, total_value)
		VALUES (2000000005, 'late-battle-loss', $1, 30000142, 10000002, 70112, 70122, 587, 25, 250000000)`,
		start.Add(35*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if staleKills := filteredKills(laterID, query); !reflect.DeepEqual(staleKills, live) {
		t.Fatalf("alias read unpublished battle losses: %+v", staleKills)
	}
	if count, err := PrepareBattleReports(ctx, pool, firstID, laterID); err != nil || count != 1 {
		t.Fatalf("prepared %d revised reports: %v", count, err)
	}
	updated, err := reader.BattleReport(ctx, laterID)
	if err != nil || updated.Losses.LossCount != 4 || len(updated.Losses.Biggest) != 4 {
		t.Fatalf("merged report was not refreshed: %+v, %v", updated.Losses, err)
	}
	if newKills := filteredKills(laterID, query); len(newKills) != 2 || newKills[0].KillmailID != 2000000005 {
		t.Fatalf("alias filtered losses did not pick up the late kill: %+v", newKills)
	}
	var identity struct {
		ID int64 `json:"battle_id"`
	}
	if err := json.Unmarshal(updated.Detail, &identity); err != nil || identity.ID != firstID {
		t.Fatalf("merged report identity = %d, err = %v", identity.ID, err)
	}
	if count, err := PrepareBattleReports(ctx, pool, firstID, laterID); err != nil || count != 0 {
		t.Fatalf("already prepared reports still queued: %d, %v", count, err)
	}
}

type detectedBattleCountingDB struct {
	Database
	attackers, kills, nameLookups, lossLabels atomic.Int32
}

func (db *detectedBattleCountingDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	switch {
	case strings.Contains(sql, "SELECT attacker.killmail_id, COALESCE(attacker.character_id, 0)"):
		db.attackers.Add(1)
	case strings.Contains(sql, "SELECT killmail_id, killmail_time, solar_system_id, COALESCE(region_id, 0)"):
		db.kills.Add(1)
	case strings.Contains(sql, "SELECT solar_system_id AS id, system_name AS name, security"):
		db.nameLookups.Add(1)
	case strings.Contains(sql, "SELECT ship.type_id, COALESCE(ship.name, '')"):
		db.lossLabels.Add(1)
	}
	return db.Database.Query(ctx, sql, args...)
}

func TestKillmailBattleSharesLookupAcrossTabsAndResolvesSavedReport(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_killmail_battle_")
	if err := testfixtures.SeedBattleGenerator(ctx, pool); err != nil {
		t.Fatal(err)
	}
	const killID int64 = 2000000001
	start := time.Date(2026, 9, 24, 12, 10, 0, 0, time.UTC)
	for _, table := range []string{"killmails", "killmail_attackers"} {
		if _, err := pool.Exec(ctx, "UPDATE "+table+" SET killmail_time = $1 WHERE killmail_id = 2000000002", start.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}

	shared := newFakeResponseCacheBackend()
	db := &detectedBattleCountingDB{Database: pool}
	opts := Options{DB: db, responseCache: newResponseCache(shared, 1<<20)}
	defer opts.responseCache.Close()
	req := &legacyRequest{Params: map[string]string{"id": fmt.Sprint(killID)}}
	if _, err := battleReplayHandler(opts, true)(ctx, req); err != nil {
		t.Fatalf("cold replay tab: %v", err)
	}
	if db.attackers.Load() != 1 || db.kills.Load() != 1 || db.nameLookups.Load() != 0 || db.lossLabels.Load() != 0 {
		t.Fatal("cold replay tab loaded summary names or loss labels, or repeated detection")
	}
	reader := newCachedHomepageReader(db, nil, opts.responseCache, opts.Commit)
	report, err := reader.KillmailBattleSummary(ctx, killID)
	if err != nil || len(report.Events) != 2 || db.attackers.Load() != 1 || db.kills.Load() != 2 || db.nameLookups.Load() != 1 {
		t.Fatalf("summary after cold replay did not reuse the detected participants: %v", err)
	}
	// With only the shared cache available, another replica can resolve the
	// same killmail for a tab without rerunning detection.
	other := Options{responseCache: newResponseCache(shared, 1<<20)}
	defer other.responseCache.Close()
	window, err := resolveConflictBattleWindow(ctx, other, req, true, loadSavedConflictBattleWindow)
	if err != nil || window == nil {
		t.Fatalf("load killmail battle from the shared cache: %v", err)
	}
	span, err := reader.killmailBattleRange(ctx, killID)
	if err != nil {
		t.Fatal(err)
	}
	source, _, err := loadDetectedBattleWindow(ctx, pool, span, false)
	if err != nil || len(source.Kills) != 2 || len(source.Attackers[killID]) != 3 || !reflect.DeepEqual(window.Assignment, source.Assignment) {
		t.Fatalf("cached tab has different sides from the refined input: %v", err)
	}
	if window.Kills != nil || window.Attackers != nil {
		t.Fatal("raw participants were returned to a tab on a cache hit")
	}
	// Another kill inside the fight needs its own seed lookup, but should
	// reuse the same participant data without changing the first result.
	shared.mu.Lock()
	before := shared.stores
	shared.mu.Unlock()
	const secondKill int64 = 2000000002
	second, redirectID, err := readKillmailBattle(ctx, opts, secondKill)
	if err != nil || redirectID != 0 || second == nil || second.KillmailID != secondKill || window.KillmailID != killID || !reflect.DeepEqual(second.Assignment, window.Assignment) {
		t.Fatalf("shared fight lost seed identity or participants: %v", err)
	}
	shared.mu.Lock()
	added := shared.stores - before
	shared.mu.Unlock()
	if added != 1 {
		t.Fatalf("second seed added %d cache entries, want only a seed lookup", added)
	}
	raw, err := killmailBattleHandler(other)(ctx, &legacyRequest{Params: map[string]string{"id": fmt.Sprint(secondKill)}})
	if err != nil {
		t.Fatalf("other replica could not render the second seed from the shared detail: %v", err)
	}
	expected, err := buildBattleDetail(ctx, Options{DB: pool}, source, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	expected["killmail_id"] = secondKill
	want, err := json.Marshal(normalizeJSON(expected))
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(raw.Body)
	if err != nil || !bytes.Equal(want, got) {
		t.Fatalf("second seed differs from the original public detail: %s vs %s (%v)", got, want, err)
	}
	losses, err := reader.BattleLosses(ctx, 1, killID)
	if err != nil || len(losses) != 2 || losses[0].ID != killID || losses[0].GroupName != "Frigate" {
		t.Fatalf("killmail battle losses = %+v, err = %v", losses, err)
	}
	otherReader := newCachedHomepageReader(nil, nil, other.responseCache, other.Commit)
	cached, err := otherReader.BattleLosses(ctx, 1, killID)
	if err != nil || !reflect.DeepEqual(losses, cached) {
		t.Fatalf("other replica did not reuse the loss window: %+v, err = %v", cached, err)
	}
	if _, _, err := readKillmailBattle(ctx, opts, 2000000004); err == nil {
		t.Fatal("an isolated killmail unexpectedly resolved to a battle")
	}

	// The range and the shared participants can be evicted separately.
	other.responseCache.DeleteMatching(ctx, "shrike:homepage:v1:"+reader.commit+":killmail-battle-core:*")
	dbLess := Options{responseCache: newResponseCache(shared, 0), Commit: opts.Commit}
	defer dbLess.responseCache.Close()
	if _, _, err := readKillmailBattle(ctx, dbLess, killID); err == nil {
		t.Fatal("an evicted participant cache without a database should return an error")
	}

	id, err := battle.Store(ctx, pool, &battle.Detected{
		SolarSystemID: 30000142, RegionID: 10000002, Start: start,
		End: start.Add(5 * time.Minute), DurationMinutes: 5,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	invalidateConflictBattleCache(ctx, opts)
	saved, err := resolveConflictBattleWindow(ctx, opts, req, true, loadSavedConflictBattleWindow)
	if err != nil || saved == nil || saved.BattleID != int32(id) {
		t.Fatalf("killmail battle after its cache expires = %+v, %v; want battle %d", saved, err, id)
	}
}

func TestKillmailPageAndPublicAPIShareDetailCache(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_killmail_cache_")
	if err := testfixtures.SeedBattleGenerator(ctx, pool); err != nil {
		t.Fatal(err)
	}
	service := New(Options{DB: pool, ResponseCacheBytes: 1024 * 1024})
	t.Cleanup(service.Close)
	const id = 2000000001
	page, found, err := service.Homepage().KillmailPage(ctx, id)
	if err != nil || !found || page.TotalValue != 150_000_000 {
		t.Fatalf("source killmail = %v, found = %v, err = %v", page.TotalValue, found, err)
	}
	if _, err := pool.Exec(ctx, "UPDATE killmails SET total_value = 1 WHERE killmail_id = $1", id); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/killmail/2000000001", "/api/killmails/2000000001"} {
		w := httptest.NewRecorder()
		service.Site().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		var data KillmailPageData
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil || w.Code != http.StatusOK || data.TotalValue != page.TotalValue {
			t.Fatalf("%s did not reuse the detail document: status %d, ISK %v, err = %v", path, w.Code, data.TotalValue, err)
		}
	}
}

func TestBattlePriceDeltasAndPilotMembership(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_battle_analytics_")
	if err := testfixtures.SeedBattleGenerator(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO custom_prices (type_id, date, price) VALUES
			(587,'2026-01-01',100), (587,'2026-12-01',150),
			(101,'2026-01-01',25), (102,'2026-01-01',50);
		INSERT INTO prices (type_id, region_id, date, average) VALUES
			(587,10000002,'2026-01-01',40), (587,10000002,'2026-08-01',80),
			(587,10000002,'2026-11-01',90), (587,10000033,'2026-08-01',200),
			(100,10000002,'2026-01-01',20), (102,10000002,'2026-01-01',50);
		INSERT INTO killmail_attackers (killmail_id, attacker_index, character_id, ship_type_id, damage_done, killmail_time)
		VALUES (2000000001,10,999999,587,999,'2026-09-10'),
		       (2000000001,11,999998,NULL,999,'2026-09-24T12:10:00Z');`); err != nil {
		t.Fatal(err)
	}
	start, _ := time.Parse(time.RFC3339, testfixtures.GeneratorStart)
	end := start.Add(30 * time.Minute)
	got, err := loadConflictPriceDeltas(ctx, pool, []int32{587, 100, 101, 102, 587, 0}, end)
	if err != nil || !reflect.DeepEqual(got, map[int32]float64{587: 70, 101: 25}) {
		t.Fatalf("battle deltas = %v, err %v", got, err)
	}
	window := conflictBattleWindow{SystemIDs: []int32{30000142}, Start: start, End: end}
	rows, err := loadBattleIntelPilots(ctx, pool, window)
	if err != nil {
		t.Fatal(err)
	}
	damage := make(map[int64]int64)
	for _, pilot := range rows {
		damage[conflictInt(pilot, "character_id")] = conflictInt(pilot, "damage_done")
	}
	if !reflect.DeepEqual(damage, map[int64]int64{70131: 8000, 70132: 10000, 70133: 1000}) {
		t.Fatalf("pilot damage = %v", damage)
	}
}

func TestDetectedBattleSummaryMatchesExistingDetailAndInclusiveLosses(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_detected_summary_")
	if err := testfixtures.SeedBattleGenerator(ctx, pool); err != nil {
		t.Fatal(err)
	}
	const seed, secondSeed = int64(2000000001), int64(2000000002)
	for _, table := range []string{"killmails", "killmail_attackers"} {
		if _, err := pool.Exec(ctx, "UPDATE "+table+" SET killmail_time = '2026-09-24T12:11:00Z' WHERE killmail_id = $1", secondSeed); err != nil {
			t.Fatal(err)
		}
	}
	span, err := findKillmailBattleRange(ctx, pool, seed)
	if err != nil || span.FirstKill.IsZero() {
		t.Fatalf("seed window: %+v, %v", span, err)
	}
	// The explorer includes this kill at the exact end. Team assignment
	// uses the clipped detection range, which must exclude it.
	if _, err := pool.Exec(ctx, `INSERT INTO killmails(killmail_id, killmail_hash, killmail_time, solar_system_id)
		VALUES (2000000005, 'at-end', $1, $2)`, span.End, span.SystemID); err != nil {
		t.Fatal(err)
	}
	cache := newResponseCache(newFakeResponseCacheBackend(), 1<<20)
	defer cache.Close()
	db := &detectedBattleCountingDB{Database: pool}
	reader := newCachedHomepageReader(db, nil, cache, "summary-test")
	// Fix the range independently of the late arrival, like a cached seed.
	for _, id := range []int64{seed, secondSeed} {
		key := fmt.Sprintf("killmail-battle-range:%d", id)
		if _, err := cachedHomepage(ctx, reader, key, time.Minute, func(context.Context) (killmailBattleRange, error) { return span, nil }); err != nil {
			t.Fatal(err)
		}
	}
	report, err := reader.KillmailBattleSummary(ctx, seed)
	if err != nil {
		t.Fatal(err)
	}
	if db.attackers.Load() != 1 || db.kills.Load() != 1 || db.lossLabels.Load() != 1 {
		t.Fatal("cold summary did not share its inclusive kill scan with the loss explorer")
	}
	if _, err := battleReplayHandler(Options{DB: db, responseCache: cache, Commit: reader.commit}, true)(ctx, &legacyRequest{Params: map[string]string{"id": fmt.Sprint(secondSeed)}}); err != nil || db.attackers.Load() != 1 || db.kills.Load() != 1 || db.nameLookups.Load() != 1 {
		t.Fatalf("replay on second seed after cold summary repeated detection or name lookups: %v", err)
	}
	window, _, err := loadDetectedBattleWindow(ctx, pool, span, false)
	if err != nil {
		t.Fatal(err)
	}
	window.KillmailID = seed
	old, err := buildBattleDetail(ctx, Options{DB: pool}, window, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	delete(old, "killmail_id")
	want, err := json.Marshal(normalizeJSON(old))
	if err != nil || string(report.Detail) != string(want) {
		t.Fatalf("summary detail differs from public representation: %s vs %s (%v)", report.Detail, want, err)
	}
	losses, err := readBattleLosses(ctx, Options{DB: pool}, &window)
	if err != nil || len(losses) != 3 || len(window.Kills) != 2 || !reflect.DeepEqual(report.Events, losses) {
		t.Fatalf("losses across the detection boundary: %+v vs %+v, %v", report.Events, losses, err)
	}
	loss := report.Events[0]
	at, err := time.Parse(time.RFC3339Nano, loss.Time)
	if err != nil {
		t.Fatal(err)
	}
	for side := range 2 {
		req := &legacyRequest{Params: map[string]string{"id": fmt.Sprint(secondSeed)}, Query: url.Values{
			"side": {strconv.Itoa(side)}, "from": {fmt.Sprint(at.UnixMilli())}, "to": {fmt.Sprint(at.UnixMilli() + 1)},
			"group": {fmt.Sprint(loss.GroupID)}, "minIsk": {fmt.Sprint(loss.Value)},
		}}
		filtered, err := battleKilllistHandler(Options{DB: db, responseCache: cache, Commit: reader.commit}, true)(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		list, err := decodeKilllistPayload(filtered)
		if err != nil {
			t.Fatal(err)
		}
		if side == window.Assignment.CorpTeam[int32(loss.CorpID)] {
			if len(list.Kills) != 1 || list.Kills[0].KillmailID != loss.ID {
				t.Fatalf("side %d lost the selected loss: %v", side, list.Kills)
			}
		} else if len(list.Kills) != 0 {
			t.Fatalf("side %d included an opposing loss: %v", side, list.Kills)
		}
	}
	// A second seed with no database can reuse the projection; the page
	// path must not have stored the large attacker list in the window cache.
	other := newCachedHomepageReader(nil, nil, cache, "summary-test")
	hit, err := other.KillmailBattleSummary(ctx, secondSeed)
	if err != nil || !reflect.DeepEqual(report, hit) {
		t.Fatalf("second seed did not reuse the summary: %v", err)
	}
	entry, ok := cache.Load(ctx, reader.cacheKey("killmail-battle-core:"+span.cacheSuffix()))
	if !ok || bytes.Contains(entry.Body, []byte(`"KillmailID"`)) || bytes.Contains(entry.Body, []byte(`"CharacterID"`)) {
		t.Fatal("detected core missing or includes unaggregated kills/attackers")
	}
	t.Run("concurrent summary and tab", func(t *testing.T) {
		db := &detectedBattleCountingDB{Database: pool}
		cache := newResponseCache(newFakeResponseCacheBackend(), 1<<20)
		t.Cleanup(cache.Close)
		reader := newCachedHomepageReader(db, nil, cache, "concurrent-test")
		opts := Options{DB: db, responseCache: cache, Commit: reader.commit}
		var group errgroup.Group
		for i := range 12 {
			group.Go(func() error {
				req := &legacyRequest{Params: map[string]string{"id": fmt.Sprint(seed)}}
				switch i % 3 {
				case 0:
					_, err := reader.KillmailBattleSummary(ctx, seed)
					return err
				case 1:
					_, err := killmailBattleHandler(opts)(ctx, req)
					return err
				default:
					_, _, err := readKillmailBattle(ctx, opts, seed)
					return err
				}
			})
		}
		if err := group.Wait(); err != nil {
			t.Fatal(err)
		}
		if db.attackers.Load() != 1 || db.nameLookups.Load() != 1 || db.lossLabels.Load() != 1 {
			t.Fatalf("concurrent readers did not coalesce: %d attacker, %d name, %d label queries", db.attackers.Load(), db.nameLookups.Load(), db.lossLabels.Load())
		}
	})

	// A refreshed core must not pick up a still-cached detail or loss list
	// produced from the prior totals, even if the bounds have not changed.
	if _, err := pool.Exec(ctx, "UPDATE killmails SET total_value = 420000001 WHERE killmail_id = $1", seed); err != nil {
		t.Fatal(err)
	}
	cache.DeleteMatching(ctx, reader.cacheKey("killmail-battle-core:*"))
	refreshed, err := reader.KillmailBattleSummary(ctx, seed)
	if err != nil || len(refreshed.Events) != 3 || refreshed.Events[0].Value != 420000001 || bytes.Equal(refreshed.Detail, report.Detail) {
		t.Fatalf("refreshed core returned stale detail or losses: %v", err)
	}
	id, err := battle.Store(ctx, pool, &battle.Detected{SolarSystemID: span.SystemID, RegionID: span.RegionID, Start: span.Start, End: span.End}, nil)
	if err != nil {
		t.Fatal(err)
	}
	invalidateConflictBattleCache(ctx, Options{responseCache: cache})
	redirect, err := reader.KillmailBattleSummary(ctx, seed)
	if err != nil || int64(redirect.RedirectID) != id || len(redirect.Events) != 0 {
		t.Fatalf("saved battle did not replace detected summary: %v, %v", redirect, err)
	}
}
