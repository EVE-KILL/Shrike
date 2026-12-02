package api

import (
	"bytes"
	"encoding/json"
	"net/url"
	"testing"
)

func TestEntityProfileHistoryAndPublicDetailCacheIndependently(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_entity_profile_")
	_, err := pool.Exec(ctx, `
		INSERT INTO characters(character_id, name) VALUES (71001, 'Pilot'), (71002, 'New pilot');
		INSERT INTO corporations(corporation_id, name, ticker) VALUES (72001, 'Corp', 'CORP');
		INSERT INTO character_corporation_history(character_id, record_id, corporation_id, start_date)
			VALUES (71001, 1, 72001, CURRENT_DATE - 2);
		INSERT INTO corporation_alliance_history(corporation_id, record_id, alliance_id, start_date)
			VALUES (72001, 2, NULL, CURRENT_DATE);
		INSERT INTO stats(entity_type, entity_id, period_type, period_start, kills, losses)
			VALUES (0, 71001, 0, CURRENT_DATE, 3, 1);
		INSERT INTO stats_breakdowns(entity_type, entity_id, dim_category, dim_id, period_type, period_start, kills)
			VALUES (0, 71001, 0, 587, 2, CURRENT_DATE, 3);`)
	if err != nil {
		t.Fatal(err)
	}
	reader := newCachedHomepageReader(pool, nil, NewResponseCache(nil, 1<<20), "profile-test")
	for _, tc := range []struct {
		kind, historyField string
		id                 int64
	}{
		{"character", "corporationHistory", 71001},
		{"corporation", "allianceHistory", 72001},
	} {
		for range 2 { // Exercise both freshly loaded and JSON-decoded cached values.
			header, err := reader.EntityProfile(ctx, tc.kind, tc.id, false)
			if err != nil || header[tc.kind] == nil || header[tc.historyField] != nil || header["topShips"] != nil {
				t.Fatalf("%s profile: %#v, %v", tc.kind, header, err)
			}
			public, err := reader.EntityDetail(ctx, tc.kind, tc.id)
			if err != nil || public[tc.historyField] == nil || (tc.kind == "character" && public["topShips"] == nil) {
				t.Fatalf("%s public detail: %#v, %v", tc.kind, public, err)
			}
			history, err := reader.EntityProfile(ctx, tc.kind, tc.id, true)
			if err != nil || history["topShips"] != nil {
				t.Fatalf("%s history: %#v, %v", tc.kind, history, err)
			}
			for key, value := range history {
				got, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				want, err := json.Marshal(public[key])
				if err != nil || string(got) != string(want) {
					t.Fatalf("%s history differs at %s: %s vs %s (%v)", tc.kind, key, got, want, err)
				}
			}
			data, err := json.Marshal(history[tc.historyField])
			var entries []struct{ Kills, Losses int }
			if err != nil || json.Unmarshal(data, &entries) != nil || len(entries) != 1 || (tc.kind == "character" && (entries[0].Kills != 3 || entries[0].Losses != 1)) {
				t.Fatalf("%s history or stint totals changed: %s", tc.kind, data)
			}
		}
	}
	empty, err := reader.EntityProfile(ctx, "character", 71002, true)
	if err != nil || empty["corporationHistoryQueued"] != true {
		t.Fatalf("missing history: %#v, %v", empty, err)
	}
	missing, err := reader.EntityProfile(ctx, "character", 71003, false)
	if err != nil || missing != nil {
		t.Fatalf("missing profile: %#v, %v", missing, err)
	}
}

func TestEntityHistoryReusesHeaderAndAssignsTiedStintsByRecordID(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_entity_history_")
	_, err := pool.Exec(ctx, `
		INSERT INTO characters(character_id, name) VALUES (71001, 'Pilot');
		INSERT INTO character_corporation_history(character_id, record_id, corporation_id, start_date) VALUES
			(71001, 1, 72001, CURRENT_DATE - INTERVAL '3 years'),
			(71001, 2, 72002, CURRENT_DATE - 2),
			(71001, 3, 72003, CURRENT_DATE - 2);
		INSERT INTO stats(entity_type, entity_id, period_type, period_start, kills, losses) VALUES
			(0, 71001, 2, (CURRENT_DATE - INTERVAL '18 months')::date - 1, 1, 1),
			(0, 71001, 2, (CURRENT_DATE - INTERVAL '18 months')::date, 999, 999),
			(0, 71001, 1, (CURRENT_DATE - INTERVAL '18 months')::date, 2, 2),
			(0, 71001, 1, CURRENT_DATE - 365, 999, 999),
			(0, 71001, 0, CURRENT_DATE - 365, 4, 4),
			(0, 71001, 0, CURRENT_DATE - 2, 8, 8);`)
	if err != nil {
		t.Fatal(err)
	}
	db := &dashboardCountingDB{Database: pool}
	reader := newCachedHomepageReader(db, nil, NewResponseCache(nil, 1<<20), "history-reuse")
	header, err := reader.EntityProfile(ctx, "character", 71001, false)
	if err != nil {
		t.Fatal(err)
	}
	before := db.count.Load()
	detail, err := reader.EntityProfile(ctx, "character", 71001, true)
	if err != nil {
		t.Fatal(err)
	}
	if calls := db.count.Load() - before; calls != 1 || header["corporationHistory"] != nil {
		t.Fatalf("needed %d additional history queries, header history = %v", calls, header["corporationHistory"])
	}
	rows := detail["corporationHistory"].([]map[string]any)
	if len(rows) != 3 {
		t.Fatalf("expected three stints, got %v", rows)
	}
	for i, want := range []struct{ corp, total int64 }{{72003, 8}, {72002, 0}, {72001, 7}} {
		row := rows[i]
		if int64OrZero(row["corporation_id"]) != want.corp || int64OrZero(row["kills"]) != want.total ||
			int64OrZero(row["losses"]) != want.total || row["corporation_name"] != "Unknown" {
			t.Fatalf("unexpected employment row %d: %v", i, row)
		}
	}
}

func TestEntityCombinedPageEnrichesOrderedDistinctKills(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_entity_killlist_")
	_, err := pool.Exec(ctx, `
		INSERT INTO characters(character_id, name) VALUES (71001, 'Pilot'), (71002, 'Other pilot');
		INSERT INTO inv_market_groups(market_group_id, name) VALUES (721, 'Test Ships');
		INSERT INTO inv_types(type_id, name, market_group_id) VALUES (587, 'Test Ship', 721);
		INSERT INTO solar_systems(solar_system_id, system_name, security) VALUES (30000142, 'Test System', 0.91234);
		INSERT INTO killmails(killmail_id, killmail_hash, killmail_time, victim_ship_type_id, victim_character_id, victim_ship_group_id, solar_system_id)
			SELECT id, 'test', '2026-01-01'::timestamptz + (id / 3) * interval '1 minute', 587,
			       CASE WHEN id % 2 = 0 THEN 71001 ELSE 71002 END, CASE WHEN id % 4 = 0 THEN 25 ELSE 26 END, 30000142
			FROM generate_series(1, 21) id;
		INSERT INTO killmail_attackers(killmail_id, attacker_index, character_id, final_blow, killmail_time)
			SELECT killmail_id, 0, 71001, true, killmail_time FROM killmails;
		INSERT INTO stats(entity_type,entity_id,period_type,period_start,kills,losses)
			VALUES (0,71001,0,CURRENT_DATE,21,10);`)
	if err != nil {
		t.Fatal(err)
	}
	reader := NewHomepageReader(pool)
	// The HTML feed must expose the same rows as the public route, while
	// only the public route resolves the ship market hierarchy.
	db := &dashboardCountingDB{Database: pool}
	q := url.Values{"role": {"combined"}, "limit": {"10"}}
	payload, err := loadEntityPageKilllist(ctx, Options{DB: db}, "character", 71001, &legacyRequest{Query: q})
	if err != nil {
		t.Fatal(err)
	}
	public := payload.(map[string]any)
	if got := public["kills"].([]map[string]any)[0]["ship_market_path"]; got != "/market/test-ships" {
		t.Fatalf("public ship market path = %v", got)
	}
	var expected KilllistPage
	encoded, err := json.Marshal(public)
	if err != nil || json.Unmarshal(encoded, &expected) != nil {
		t.Fatalf("decoding public killlist: %s (%v)", encoded, err)
	}
	publicReads := db.count.Swap(0)
	page, err := NewHomepageReader(db).EntityKilllist(ctx, "character", 71001, "combined", 1, 10, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if publicReads != db.count.Load()+1 {
		t.Fatalf("HTML/public query counts: %d/%d", db.count.Load(), publicReads)
	}
	// A zero-offset pgx timestamp can use time.Local while its JSON
	// round-trip uses time.UTC. Compare the actual wire representation.
	wantJSON, err := json.Marshal(expected)
	if err != nil {
		t.Fatal(err)
	}
	gotJSON, err := json.Marshal(page)
	if err != nil || !bytes.Equal(gotJSON, wantJSON) {
		t.Fatalf("HTML killlist projection: %s (%v); want %s", gotJSON, err, wantJSON)
	}

	for _, tc := range []struct {
		page        int
		after       *int64
		first, last int64
		n           int
		more        bool
	}{
		{1, nil, 21, 12, 10, true},
		{2, nil, 11, 2, 10, true},
		{3, nil, 1, 1, 1, true}, // Public numbered pages use the stats total, including both roles.
		{1, new(int64(12)), 11, 2, 10, true},
		{1, new(int64(20)), 19, 10, 10, true}, // IDs 18, 19 and 20 share a timestamp.
	} {
		result, err := reader.EntityKilllist(ctx, "character", 71001, "combined", tc.page, 10, tc.after, 0)
		if err != nil || len(result.Kills) != tc.n || result.HasMore != tc.more || result.TotalPages != 4 {
			t.Fatalf("page %d: %+v, %v", tc.page, result, err)
		}
		for index, k := range result.Kills {
			if k.KillmailID != tc.first-int64(index) || k.FinalBlowCharacterName != "Pilot" {
				t.Fatalf("page %d row %d: %+v", tc.page, index, k)
			}
		}
		if result.Kills[tc.n-1].KillmailID != tc.last || ((tc.page == 1) != (result.Cursor != nil)) {
			t.Fatalf("page %d cursor/end changed: %+v", tc.page, result)
		}
	}
	// The victim-only path already has parent kill rows. Its filters, final
	// blows and cursors have to match the ID-based combined path.
	filtered, err := reader.EntityKilllist(ctx, "character", 71001, "losses", 1, 10, new(int64(18)), 25)
	if err != nil || len(filtered.Kills) != 4 || filtered.HasMore || filtered.Cursor == nil || *filtered.Cursor != 4 {
		t.Fatalf("filtered losses: %+v, %v", filtered, err)
	}
	for i, k := range filtered.Kills {
		if k.KillmailID != int64(16-4*i) || k.VictimCharacterName != "Pilot" || k.FinalBlowCharacterName != "Pilot" {
			t.Fatalf("filtered loss %d: %+v", i, k)
		}
	}
	lossPage, err := reader.EntityKilllist(ctx, "character", 71002, "losses", 2, 10, nil, 0)
	if err != nil || len(lossPage.Kills) != 1 || lossPage.Kills[0].KillmailID != 1 || lossPage.Cursor != nil {
		t.Fatalf("numbered losses: %+v, %v", lossPage, err)
	}
	_, err = pool.Exec(ctx, `INSERT INTO killmail_attackers(killmail_id, attacker_index, character_id, killmail_time)
		VALUES (1001, 0, 71001, '2026-01-02')`)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		after   *int64
		prefix  [3]int64
		hasMore bool
	}{
		{nil, [3]int64{21, 20, 19}, true},               // Skip the orphan before taking the page and its sentinel.
		{new(int64(1002)), [3]int64{20, 18, 16}, false}, // A missing cursor time only excludes attackers.
	} {
		feed, err := reader.EntityKilllist(ctx, "character", 71001, "combined", 1, 10, tc.after, 0)
		if err != nil || len(feed.Kills) != 10 || feed.HasMore != tc.hasMore {
			t.Fatalf("combined page with orphan: %+v, %v", feed, err)
		}
		for i, id := range tc.prefix {
			if feed.Kills[i].KillmailID != id {
				t.Fatalf("row %d: got %d, want %d", i, feed.Kills[i].KillmailID, id)
			}
		}
	}
}
