package api

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/eve-kill/shrike/internal/testfixtures"
)

func TestKillmailDetailKeepsMarketPathAndSiblingsAcrossDatabaseReaders(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_killmail_detail_")
	if err := testfixtures.SeedBattleGenerator(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO inv_market_groups (market_group_id, parent_group_id, name) VALUES
			(40001,40002,'Ships & Gear'),(40002,40001,'Light Ships');
		UPDATE inv_types SET market_group_id=40002 WHERE type_id=587;
		INSERT INTO killmails(killmail_id,killmail_hash,killmail_time,solar_system_id,victim_character_id,victim_ship_type_id)
		VALUES (2000000099,'detail-sibling','2026-09-24T13:10:00.000000+01:00',30000142,70132,670);
		INSERT INTO killmail_items(killmail_id,item_index,type_id,flag_id,quantity_destroyed,parent_index)
		VALUES (2000000001,1,100,27,1,NULL),(2000000001,2,101,5,2,1);
	`); err != nil {
		t.Fatal(err)
	}
	var previous []byte
	// Hide SendBatch on the second reader to exercise the Database interface fallback.
	for _, db := range []Database{pool, struct{ Database }{pool}} {
		reader := NewHomepageReader(db)
		raw, err := reader.killmailDetail(ctx, 2000000001)
		if err != nil {
			t.Fatal(err)
		}
		if previous != nil && !bytes.Equal(previous, raw) {
			t.Fatal("batched and serial reads returned different killmail documents")
		}
		previous = raw
		var doc struct {
			Time     string         `json:"killmail_time"`
			Victim   KillmailVictim `json:"victim"`
			Siblings []struct {
				ID   int64  `json:"killmail_id"`
				Time string `json:"killmail_time"`
			} `json:"siblings"`
			Items []KillmailItem `json:"items"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		if doc.Victim.ShipMarketPath != "/market/ships-and-gear/light-ships" || doc.Time != "2026-09-24T12:10:00.000Z" {
			t.Fatalf("market path %q, time %q", doc.Victim.ShipMarketPath, doc.Time)
		}
		if len(doc.Siblings) != 1 || doc.Siblings[0].ID != 2000000099 || doc.Siblings[0].Time != "2026-09-24T12:10:00.000Z" {
			t.Fatalf("siblings = %+v", doc.Siblings)
		}
		if len(doc.Items) != 2 || !doc.Items[0].IsContainer || doc.Items[1].Slot != "container_item" || doc.Items[1].QuantityDestroyed != 2 {
			t.Fatalf("items = %+v", doc.Items)
		}
	}
}
