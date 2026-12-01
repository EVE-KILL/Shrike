package api

import (
	"strings"
	"testing"
)

func TestCorporationLossesSeekByShipGroupAndCursor(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_corp_group_losses_")
	_, err := pool.Exec(ctx, `
		INSERT INTO killmails(killmail_id, killmail_hash, killmail_time, solar_system_id,
		                      victim_corporation_id, victim_ship_group_id)
		SELECT id, 'loss', now(), 30000142,
		       CASE WHEN id BETWEEN 8001 AND 8011 OR id % 5 = 0 THEN 42 ELSE 99000 + id % 73 END,
		       CASE WHEN id BETWEEN 8001 AND 8011 OR (id % 101 = 0 AND id % 5 <> 0) THEN 25 ELSE 26 END
		FROM generate_series(1, 24000) id;
		ANALYZE killmails;`)
	if err != nil {
		t.Fatal(err)
	}
	reader := NewHomepageReader(pool)
	for _, tc := range []struct {
		after *int64
		first int64
		count int
	}{
		{nil, 8011, 10},
		{new(int64(8002)), 8001, 1},
		{new(int64(8001)), 0, 0},
	} {
		page, err := reader.EntityKilllist(ctx, "corporation", 42, "losses", 1, 10, tc.after, 25)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Kills) != tc.count || page.HasMore != (tc.after == nil) {
			t.Fatalf("unexpected page: %d rows, hasMore=%v", len(page.Kills), page.HasMore)
		}
		for i, kill := range page.Kills {
			if kill.KillmailID != tc.first-int64(i) || kill.VictimCorporationID != 42 || kill.ShipGroupID != 25 {
				t.Fatalf("unexpected loss at %d: %+v", i, kill)
			}
		}
		if tc.count == 0 {
			if page.Cursor != nil {
				t.Fatal("empty page returned a cursor")
			}
		} else if page.Cursor == nil || *page.Cursor != tc.first-int64(tc.count)+1 {
			t.Fatalf("unexpected cursor on page starting at %d", tc.first)
		}
		var after int64
		if tc.after != nil {
			after = *tc.after
		}
		scope := buildEntityKilllistScopePlan(entityKilllistConfigs[entityPageCorporation], "losses", 42, 10, after, 0, 25)
		var plan []byte
		if err := pool.QueryRow(ctx, "EXPLAIN (FORMAT JSON) "+scope.SQL, scope.Args...).Scan(&plan); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(plan), "killmails_victim_corp_ship_group_id_idx") {
			t.Fatalf("corporation and ship group did not use the combined index: %s", plan)
		}
	}
}
