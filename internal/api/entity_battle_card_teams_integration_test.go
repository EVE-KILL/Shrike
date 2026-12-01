package api

import (
	"reflect"
	"testing"
)

func TestEntityBattleCardTeamsMatchPublicRanking(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_battle_card_teams_")
	_, err := pool.Exec(ctx, `
		INSERT INTO corporations(corporation_id, name, ticker) SELECT id,name,'fixture' FROM (VALUES (10, 'Z'), (11, 'é'), (12, 'a'), (13, '')) v(id,name);
		INSERT INTO alliances(alliance_id, name, ticker) SELECT id,name,'fixture' FROM (VALUES
			(0, 'Legacy zero'), (2, 'Same'), (10, 'Same'), (100, 'A'), (101, 'A'), (102, 'A'), (103, 'é'), (104, '')) v(id,name);
		INSERT INTO battle_teams(id, battle_id, team_index, total_kills, total_isk_destroyed)
		VALUES (1, 200, 1, 6, 8.5), (2, 200, 0, NULL, NULL),
		       (3, 200, 1, 1, 99), (4, 201, 0, 1, 2), (5, 202, 0, 1, 2), (6, 204, 0, 1, 2);
		-- Teams sharing an index use the totals belonging to the earliest member.
		-- Several organizations tie at the cutoff including missing and empty names.
		INSERT INTO battle_team_members(id,battle_team_id,corporation_id,alliance_id,kills,isk_destroyed) VALUES
			(1,3,12,100,2,43.25),(2,1,13,101,2,42.25),(3,1,12,102,2,42.25),
			(4,1,11,103,2,42.25),(5,1,11,104,2,42.25),(6,3,10,105,2,42.25),
			(7,3,14,106,2,42.25),(8,1,14,107,2,42.25),(9,1,99,108,NULL,NULL),
			(10,1,10,NULL,1,0),(11,3,12,0,31,20),(12,1,13,100,1,0),
			(13,1,0,109,90000,1e16),(14,4,0,NULL,1,0),
			(15,5,10,0,4,0),(16,5,99,NULL,1,0),
			(17,6,12,2,1,0),(18,6,12,10,1,0);
	`)
	if err != nil {
		t.Fatal(err)
	}
	cards := []EntityBattleEntry{{BattleID: 202}, {BattleID: 200}, {BattleID: 203}, {BattleID: 201}, {BattleID: 204}}
	maps := make([]map[string]any, len(cards))
	for i := range cards {
		maps[i] = map[string]any{"battle_id": cards[i].BattleID}
	}
	if err := attachConflictBattleListTeams(ctx, pool, maps); err != nil {
		t.Fatal(err)
	}
	want, err := entityConflictDecode[EntityBattlesData](jsonPayload(map[string]any{"battles": maps}))
	if err != nil {
		t.Fatal(err)
	}
	if err := attachEntityBattleCardTeams(ctx, pool, cards); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cards, want.Battles) {
		t.Fatalf("entity cards: %+v\npublic: %+v", cards, want.Battles)
	}
}
