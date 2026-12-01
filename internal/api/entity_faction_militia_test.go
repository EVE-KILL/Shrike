package api

import (
	"slices"
	"testing"
)

func TestFactionMilitiaRanksActivityBeforeCountingCurrentCorporations(t *testing.T) {
	ctx, db := localAPITestPool(t, "shrike_militia_")
	_, err := db.Exec(ctx, `
  INSERT INTO corporations(corporation_id, name, ticker) VALUES (7,'Fleet','F'), (8,'Outside','O'), (9,'Defenders','D'), (10,'Other side','OS');
  INSERT INTO characters(character_id, name, corporation_id)
  SELECT id, 'Pilot ' || id, CASE WHEN id = 1 THEN NULL WHEN id < 500 THEN 7 ELSE 8 END FROM generate_series(1,501) id;
  INSERT INTO characters(character_id, name, corporation_id) VALUES (502,'Losses',9), (700,'Opponent',10), (801,'No corporation record',11);
  INSERT INTO killmails(killmail_id, killmail_hash, killmail_time, solar_system_id, victim_ship_type_id, victim_character_id, victim_faction_id)
  VALUES (1,'one',now(),1,1,700,500002), (2,'two',now(),1,1,502,500003), (3,'three',now(),1,1,502,500003),
         (4,'old',now()-interval '31 days',1,1,501,500003), (5,'other',now(),1,1,501,500010);
  INSERT INTO killmail_attackers(killmail_id,attacker_index,killmail_time,character_id,faction_id)
  SELECT 1,id,now(),id,500003 FROM generate_series(1,501) id;
  INSERT INTO killmail_attackers(killmail_id,attacker_index,killmail_time,character_id,faction_id)
  VALUES (1,502,now(),501,500003),(1,503,now(),801,500002), (4,1,now()-interval '31 days',501,500003), (5,1,now(),501,500003);
 `)
	if err != nil {
		t.Fatal(err)
	}
	reader := NewHomepageReader(db)
	for _, tc := range []struct {
		id   int64
		want []EntityFactionMilitiaCorp
	}{
		{500003, []EntityFactionMilitiaCorp{{ID: 7, Name: "Fleet", Pilots: 498}, {ID: 9, Name: "Defenders", Pilots: 1}}},
		{500002, []EntityFactionMilitiaCorp{{ID: 10, Name: "Other side", Pilots: 1}, {ID: 11, Name: "", Pilots: 1}}},
	} {
		got, err := reader.EntityFactionMilitiaCorps(ctx, tc.id)
		if err != nil || !slices.Equal(got, tc.want) {
			t.Fatalf("faction %d militia = %v, %v; want %v", tc.id, got, err, tc.want)
		}
	}
}
