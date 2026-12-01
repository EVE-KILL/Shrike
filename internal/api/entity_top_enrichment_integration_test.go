package api

import (
	"encoding/json"
	"net/url"
	"reflect"
	"testing"
	"time"
)

func TestTopEnrichmentKeepsTiesIdentityNamespacesAndPublicISK(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_top_enrichment_")
	_, err := pool.Exec(ctx, `
		INSERT INTO inv_types(type_id,name) VALUES (10,'Ship');
		INSERT INTO solar_systems(solar_system_id,system_name) VALUES (10,'System');
		INSERT INTO regions(region_id,name) VALUES (10,'Region');
		INSERT INTO corporations(corporation_id,name,ticker,palette) VALUES (10,'Corp','C','{"main_color":"#aaa"}');
		INSERT INTO alliances(alliance_id,name,ticker,executor_corporation_id) VALUES (10,'Alliance','A',10);
		INSERT INTO stats_breakdowns(entity_type,entity_id,period_type,period_start,dim_category,dim_id,kills,losses,isk_destroyed,isk_lost)
		SELECT 1,42,0,current_date,category,id,9,3,452.5,995.25 FROM unnest(ARRAY[21,22,31,32]) category CROSS JOIN unnest(ARRAY[10,11]) id;`)
	if err != nil {
		t.Fatal(err)
	}
	db := &dashboardCountingDB{Database: pool}
	rows := entityTopEmpty()
	for _, key := range []string{"shipsUsed", "systems", "regions", "killedCorporations", "killedAlliances", "killedByCorporations", "killedByAlliances"} {
		rows[key] = []map[string]any{{"id": int64(11), "count": float64(3)}, {"id": int64(10), "count": float64(3)}}
	}
	rows["killedByAlliances"] = []map[string]any{{"id": int64(0), "count": float64(1)}}
	if err := attachEntityTopRightNames(ctx, db, rows); err != nil {
		t.Fatal(err)
	}
	if db.count.Load() != 1 {
		t.Fatalf("expected one enrichment query, got %d", db.count.Load())
	}
	for key, name := range map[string]string{"shipsUsed": "Ship", "systems": "System", "regions": "Region", "killedCorporations": "Corp", "killedByCorporations": "Corp", "killedAlliances": "Alliance"} {
		r := rows[key].([]map[string]any)
		if r[0]["id"] != int64(11) || r[0]["name"] != "Unknown" || r[1]["id"] != int64(10) || r[1]["name"] != name {
			t.Errorf("%s reordered ties or conflated IDs: %v", key, r)
		}
		_, palette := r[1]["palette"]
		if palette != (name == "Corp" || name == "Alliance") || palette && r[1]["palette"] == nil {
			t.Errorf("%s palette changed: %v", key, r)
		}
	}
	if _, exists := rows["killedByAlliances"].([]map[string]any)[0]["palette"]; exists {
		t.Fatal("unexpected palette on an invalid-ID-only ranking")
	}
	req := &legacyRequest{Query: url.Values{"days": {"7"}}}
	public, err := loadEntityPageTopLists(ctx, Options{DB: pool}, "corporation", 42, req)
	if err != nil {
		t.Fatal(err)
	}
	result := public.(map[string]any)
	for key, isk := range map[string]float64{"killed": 452.5, "killedBy": 995.25} {
		got := result[key].(map[string][]map[string]any)["alliances"]
		if len(got) != 2 || int64OrZero(got[0]["id"]) != 10 || int64OrZero(got[1]["id"]) != 11 || float64OrZero(got[0]["isk_value"]) != isk {
			t.Fatalf("%s: %v", key, got)
		}
	}
	page, err := NewHomepageReader(pool).EntityTopLists(ctx, "corporation", 42, 7)
	if err != nil {
		t.Fatal(err)
	}
	var expected EntityTopLists
	raw, _ := json.Marshal(public)
	if err := json.Unmarshal(raw, &expected); err != nil || !reflect.DeepEqual(expected, page) {
		t.Fatalf("public and page sidebar disagree: %v", err)
	}
}

func TestAchievementCatalogueSeparatesAwardProgressAndRetainsAPIFields(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_achievement_catalogue_")
	when := time.Date(2026, 1, 7, 5, 0, 3, 123456000, time.UTC)
	_, err := pool.Exec(ctx, `INSERT INTO entity_achievements(entity_id,achievement_id,current_count,threshold,completion_tiers,is_completed,points,completed_at) VALUES
		(42,'babys_first_kill',13,17,3,true,7,$1),(42,'unknown_retired_definition',5,1,1,true,1,NULL)`, when)
	if err != nil {
		t.Fatal(err)
	}
	reader := NewHomepageReader(pool)
	got, err := reader.EntityAchievements(ctx, 42)
	if err != nil {
		t.Fatal(err)
	}
	empty, err := reader.EntityAchievements(ctx, 99)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(achievementCatalogue) || len(empty) != len(got) {
		t.Fatal("missing catalogue entries")
	}
	i := achievementIndex["babys_first_kill"]
	completed, parseErr := time.Parse(time.RFC3339Nano, got[i].CompletedAt)
	if got[i].CurrentCount != 13 || got[i].Threshold != 17 || got[i].NextThreshold != 0 || got[i].Level != 1 || got[i].Points != 7 || parseErr != nil || !completed.Equal(when) || empty[i].CurrentCount != 0 {
		t.Fatalf("award mismatch: %+v", got[i])
	}
	got[i].LevelThresholds[0] = 777
	if empty[i].LevelThresholds[0] == 777 {
		t.Fatal("catalogue requests share mutable state")
	}
	raw, err := loadEntityPageAchievements(ctx, Options{DB: pool}, "character", 42, nil)
	if err != nil {
		t.Fatal(err)
	}
	bytes, err := json.Marshal(normalizeJSON(raw))
	if err != nil {
		t.Fatal(err)
	}
	var payload struct{ Achievements []map[string]any }
	if err := json.Unmarshal(bytes, &payload); err != nil {
		t.Fatal(err)
	}
	progress := payload.Achievements[i]
	if progress["completion_tiers"] != float64(3) || progress["completed_at"] != "2026-01-07T05:00:03.123Z" || len(progress) != 17 || payload.Achievements[i+1]["completed_at"] != nil {
		t.Fatalf("public award changed: %v", progress)
	}
}

func TestTopMemberListsFetchSharedPilotPalettesOnce(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_top_members_")
	_, err := pool.Exec(ctx, `
		INSERT INTO corporations(corporation_id,name,ticker,palette) VALUES (10,'Corp','C','{"main_color":"#aaa"}');
		INSERT INTO alliances(alliance_id,name,ticker) VALUES (20,'Alliance','A');
		INSERT INTO characters(character_id,name,corporation_id,alliance_id,achievement_points) VALUES (11,'Pilot',10,20,7);
		INSERT INTO character_corporation_history(character_id,record_id,corporation_id,start_date) VALUES(11,1,10,now());
		INSERT INTO killmails(killmail_id,killmail_hash,killmail_time,solar_system_id,is_solo,total_value) VALUES(1,'x',now(),1,true,19);
		INSERT INTO killmail_attackers(killmail_id,attacker_index,killmail_time,character_id,corporation_id,alliance_id,final_blow,points)
		VALUES(1,0,now(),11,10,20,true,4);`)
	if err != nil {
		t.Fatal(err)
	}
	db := &dashboardCountingDB{Database: pool}
	for _, tc := range []struct {
		kind string
		id   int64
	}{{"corporation", 10}, {"alliance", 20}} {
		db.count.Store(0)
		result, err := loadEntityTopLeft(ctx, db, tc.kind, tc.id, entityTopPeriod{Days: 7})
		if err != nil {
			t.Fatal(err)
		}
		if db.count.Load() != 7 {
			t.Fatalf("%s left issued %d reads", tc.kind, db.count.Load())
		}
		for key, want := range map[string]float64{"charactersByKills": 1, "charactersByPoints": 4, "charactersByIsk": 19, "soloKillers": 1, "achievementPoints": 7} {
			r := result[key].([]map[string]any)
			if len(r) != 1 || r[0]["id"] != int64(11) || r[0]["count"] != want || r[0]["palette"] == nil {
				t.Fatalf("%s %s: %v", tc.kind, key, r)
			}
		}
		expectRecent, expectCorp := 0, 1
		if tc.kind == "corporation" {
			expectRecent, expectCorp = 1, 0
		}
		if len(result["recentMembers"].([]map[string]any)) != expectRecent || len(result["corporationsByKills"].([]map[string]any)) != expectCorp {
			t.Fatalf("%s has wrong member lists", tc.kind)
		}
	}
}

func TestSidebarOpponentCountsAtSharedSystemTime(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_top_sidebar_keys_")
	_, err := pool.Exec(ctx, `
		INSERT INTO killmails(killmail_id,killmail_hash,killmail_time,solar_system_id,victim_character_id,total_value)
		VALUES (1,'one',current_date-1,30000142,42,3),(2,'two',current_date-1,30000142,42,3),
		       (3,'three',current_date-1,30000143,42,3),(4,'unrelated',current_date-1,30000142,19,3),
		       (5,'old',current_date-10,30000142,42,3);
		INSERT INTO killmail_attackers(killmail_id,attacker_index,killmail_time,character_id)
		SELECT killmail_id,0,killmail_time,99 FROM killmails
		UNION ALL SELECT 1,1,killmail_time,99 FROM killmails WHERE killmail_id=1
		UNION ALL SELECT 2,1,killmail_time,98 FROM killmails WHERE killmail_id=2;
	`)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := loadEntityPageTopLists(ctx, Options{DB: pool}, "character", 42, &legacyRequest{Query: url.Values{"days": {"7"}}})
	if err != nil {
		t.Fatal(err)
	}
	page, err := NewHomepageReader(pool).EntityTopLists(ctx, "character", 42, 7)
	if err != nil {
		t.Fatal(err)
	}
	var expected EntityTopLists
	encoded, _ := json.Marshal(raw)
	if err := json.Unmarshal(encoded, &expected); err != nil {
		t.Fatal(err)
	}
	peers := page.KilledBy.Characters
	if !reflect.DeepEqual(expected, page) || len(peers) != 2 || peers[0].ID != 99 || peers[0].Count != 3 || peers[1].ID != 98 || peers[1].Count != 1 {
		t.Fatalf("shared system/time changed participants: %+v", peers)
	}
}
