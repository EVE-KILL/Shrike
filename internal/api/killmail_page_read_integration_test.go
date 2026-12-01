package api

import (
	"testing"
	"time"
)

func TestKillmailAttackerCategoryDistinguishesCorporationOwnedModules(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_killmail_read_")
	if _, err := pool.Exec(ctx, `INSERT INTO inv_groups(group_id,name,category_id) VALUES(25,'Frigate',6),(1656,'Structure weapon',66);
        INSERT INTO inv_types(type_id,name,group_id) VALUES(587,'Rifter',25),(35928,'Standup Arcing Vorton Projector I',1656)`); err != nil {
		t.Fatal(err)
	}
	killTime := time.Now().UTC()
	if _, err := pool.Exec(ctx, `INSERT INTO killmails(killmail_id,killmail_hash,killmail_time,solar_system_id,victim_ship_type_id) VALUES(200000099,'test',$1,30000142,587)`, killTime); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO killmail_attackers(killmail_id,killmail_time,attacker_index,corporation_id,ship_type_id,damage_done,final_blow) VALUES(200000099,$1,0,77,35928,100,false),(200000099,$1,1,78,587,50,true)`, killTime); err != nil {
		t.Fatal(err)
	}
	data, found, err := NewHomepageReader(&campaignCreatorTestDB{pool}).KillmailPage(ctx, 200000099)
	if err != nil || !found {
		t.Fatalf("killmail read: found=%v error=%v", found, err)
	}
	if len(data.Attackers) != 2 || data.Attackers[0].CharacterID != nil || data.Attackers[0].ShipCategoryID == nil || *data.Attackers[0].ShipCategoryID != 66 || data.Attackers[1].ShipCategoryID == nil || *data.Attackers[1].ShipCategoryID != 6 {
		t.Fatalf("attacker categories or ordering lost: %+v", data.Attackers)
	}
}

func TestKillmailContainerFlagsFromItemHierarchy(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_killmail_items_")
	_, err := pool.Exec(ctx, `INSERT INTO killmails(killmail_id,killmail_hash,killmail_time,solar_system_id)
		VALUES(200000098,'cargo',now(),30000142);
		INSERT INTO killmail_items(killmail_id,item_index,type_id,flag_id,parent_index) VALUES
		(200000098,0,34,5,NULL), (200000098,1,34,5,0), (200000098,2,34,5,NULL),
		(200000098,3,34,5,2), (200000098,4,34,5,3), (200000098,5,34,5,2)`)
	if err != nil {
		t.Fatal(err)
	}
	data, found, err := NewHomepageReader(&campaignCreatorTestDB{pool}).KillmailPage(ctx, 200000098)
	if err != nil || !found {
		t.Fatalf("read killmail: found=%v err=%v", found, err)
	}
	want := []bool{false, false, true, true, false, false}
	if len(data.Items) != len(want) {
		t.Fatalf("got %d items, want %d", len(data.Items), len(want))
	}
	for i, item := range data.Items {
		if item.ItemIndex != i || item.IsContainer != want[i] {
			t.Errorf("item %d: index=%d container=%v, want %v", i, item.ItemIndex, item.IsContainer, want[i])
		}
	}
}
