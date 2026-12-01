package api

import (
	"net/url"
	"reflect"
	"strconv"
	"testing"
)

func TestEntityBattleCardsMatchDashboard(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_entity_battles_")
	_, err := pool.Exec(ctx, `
		INSERT INTO characters(character_id, name, corporation_id)
		VALUES (501,'Active pilot',101),(502,'Unaffiliated pilot',NULL);
		INSERT INTO corporations(corporation_id, name, ticker)
		VALUES (101,'Active corporation','ACT'),(102,'Historical corporation','OLD');
		INSERT INTO alliances(alliance_id, name, ticker) VALUES (201,'Active alliance','ALL');
		INSERT INTO solar_systems(solar_system_id, system_name, security) VALUES (1,'System',-0.4);
		INSERT INTO regions(region_id, name) VALUES (1,'Region');
		INSERT INTO battles(battle_id, solar_system_id, region_id, start_time, end_time, duration_minutes,
			kill_count, total_isk_destroyed, is_multi_party)
		SELECT n, n%2+1, NULLIF(n%2,0), t, t+interval '8 minutes', 8, 12, 123.45, true
		FROM generate_series(1,4400) n
		CROSS JOIN LATERAL (SELECT TIMESTAMPTZ '2021-01-01' + (n/3)*interval '1 minute') stamp(t);
		INSERT INTO battle_teams(id, battle_id, team_index, total_kills, total_isk_destroyed)
		SELECT n,n,0,9,91.25 FROM generate_series(1,4400) n;
		INSERT INTO battle_team_members(battle_team_id, corporation_id, alliance_id, kills, isk_destroyed)
		SELECT id,101,201,3,39.75 FROM battle_teams WHERE id <= 2200 OR id BETWEEN 4201 AND 4300;
		-- An entity with a large archive but just one membership in the recent window.
		INSERT INTO battle_team_members(battle_team_id, corporation_id)
		SELECT n,102 FROM generate_series(1,65) n CROSS JOIN generate_series(1,32);
		INSERT INTO battle_team_members(battle_team_id, corporation_id) VALUES (4400,102);
		-- A second participating team must never duplicate a card or alter the page boundary.
		INSERT INTO battle_teams(id, battle_id, team_index, total_kills) VALUES (9000,4300,1,7);
		INSERT INTO battle_team_members(battle_team_id, corporation_id, alliance_id, kills)
		VALUES (9000,101,201,2),(9000,103,NULL,1);
		ANALYZE battles;
		ANALYZE battle_teams;
		ANALYZE battle_team_members;`)
	if err != nil {
		t.Fatal(err)
	}
	reader := NewHomepageReader(pool)
	for _, test := range []struct {
		kind  string
		id    int64
		page  int
		first int64
		count int
	}{
		{entityPageCharacter, 501, 1, 4300, 50},
		{entityPageCorporation, 101, 2, 4250, 50},
		{entityPageAlliance, 201, 3, 2200, 50},
		{entityPageCorporation, 102, 1, 4400, 50},
		{entityPageCorporation, 102, 2, 16, 16},
		{entityPageCorporation, 103, 1, 4300, 1},
		{entityPageAlliance, 999, 1, 0, 0},
		{entityPageCharacter, 501, 10001, 0, 0},
		{entityPageAlliance, 201, 1000000, 0, 0},
		{entityPageCorporation, 101, 1000000, 0, 0},
	} {
		t.Run(test.kind+"/"+strconv.FormatInt(test.id, 10)+"/"+strconv.Itoa(test.page), func(t *testing.T) {
			got, err := reader.EntityBattles(ctx, test.kind, test.id, test.page)
			if err != nil {
				t.Fatal(err)
			}
			kind, id := test.kind, test.id
			if kind == entityPageCharacter {
				kind, id = entityPageCorporation, 101
			}
			query := url.Values{kind + "Id": {strconv.FormatInt(id, 10)}, "page": {strconv.Itoa(test.page)}}
			payload, err := readConflictBattles(Options{DB: pool}, false)(ctx, entityConflictRequest(query))
			if err != nil {
				t.Fatal(err)
			}
			want, err := entityConflictDecode[EntityBattlesData](payload)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("page differs from dashboard: got %+v, want %+v", got, want)
			}
			if got.Page != min(test.page, conflictMaximumPage) || got.Battles == nil || len(got.Battles) != test.count {
				t.Fatalf("page=%d, rows=%d, want page=%d, rows=%d", got.Page, len(got.Battles), min(test.page, conflictMaximumPage), test.count)
			}
			if test.count > 0 && got.Battles[0].BattleID != test.first {
				t.Errorf("first battle=%d, want %d", got.Battles[0].BattleID, test.first)
			}
		})
	}
	for _, id := range []int64{502, 503} {
		value, err := reader.EntityBattles(ctx, entityPageCharacter, id, 1000000)
		if err != nil || value.Page != 1000000 || value.Battles == nil || len(value.Battles) != 0 {
			t.Errorf("character without a corporation: value=%+v err=%v", value, err)
		}
	}
}
