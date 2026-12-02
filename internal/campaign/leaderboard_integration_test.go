package campaign

import (
	"context"
	"encoding/json"
	"testing"
)

func TestCampaignPilotLeaderboards(t *testing.T) {
	ctx := context.Background()
	tx, err := campaignTestPool(t).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // discard the fixture

	_, err = tx.Exec(ctx, `
        CREATE TEMP TABLE campaign_scratch_killmails (LIKE public.campaign_scratch_killmails INCLUDING DEFAULTS);
        CREATE TEMP TABLE killmail_attackers (LIKE public.killmail_attackers INCLUDING DEFAULTS);
        CREATE TEMP TABLE campaign_side_entities (LIKE public.campaign_side_entities INCLUDING DEFAULTS);
        INSERT INTO campaign_scratch_killmails (campaign_id,killmail_id,day,killmail_time,adj_value,victim_side)
        VALUES ('scope',1,'2026-01-01','2026-01-01',100,1), ('scope',2,'2026-01-02','2026-01-02',100,NULL),
               ('scope',3,'2026-01-03','2026-01-03',50,0), ('other',4,'2026-01-03','2026-01-03',9000,NULL);
        UPDATE campaign_scratch_killmails SET solar_system_id = 30000142;
        INSERT INTO campaign_side_entities (id,campaign_id,side_index,entity_type,entity_id) VALUES
          (1,'scope',0,0,10001), (2,'scope',0,1,55), (3,'scope',1,2,77);
        INSERT INTO killmail_attackers (killmail_id,attacker_index,killmail_time,character_id,corporation_id,alliance_id)
        VALUES (1,0,'2026-01-01',10001,55,77), (1,1,'2026-01-01',10001,55,77),
               (1,2,'2026-01-01',NULL,55,77), (2,0,'2026-01-02',10001,55,77),
               (2,1,'2026-01-02',10001,66,77), (3,0,'2026-01-03',10001,66,77),
               (4,0,'2026-01-03',99999,55,77);
        INSERT INTO killmail_attackers (killmail_id,attacker_index,killmail_time,character_id,corporation_id)
        SELECT 1,i,'2026-01-01',i,55 FROM generate_series(101,112) i;
    `)
	if err != nil {
		t.Fatal(err)
	}
	readStats := func(area bool) campaignStatsBlob {
		t.Helper()
		raw, _, err := buildStats(ctx, tx, "scope", area)
		if err != nil {
			t.Fatal(err)
		}
		var stats campaignStatsBlob
		if err := json.Unmarshal(raw, &stats); err != nil {
			t.Fatal(err)
		}
		return stats
	}
	sideStats := readStats(false)
	if len(sideStats.TopKillersBySide) != 2 || len(sideStats.TopKillersOverall) != 0 {
		t.Fatalf("side campaign has %d populated sides, %d overall killers", len(sideStats.TopKillersBySide), len(sideStats.TopKillersOverall))
	}
	if _, err := tx.Exec(ctx, `DELETE FROM campaign_side_entities WHERE campaign_id='scope';
                               UPDATE campaign_scratch_killmails SET victim_side=NULL WHERE campaign_id='scope'`); err != nil {
		t.Fatal(err)
	}
	areaStats := readStats(true)
	if areaStats.TopKillersBySide == nil || len(areaStats.TopKillersBySide) != 0 {
		t.Fatalf("area campaign side leaderboard = %+v, want an empty object", areaStats.TopKillersBySide)
	}
	for _, ranking := range []struct {
		name   string
		pilots []campaignTopKiller
		count  int
		kills  int64
		value  float64
		corp   int32
	}{
		{"overall", areaStats.TopKillersOverall, 10, 4, 350, 55},
		{"side 0", sideStats.TopKillersBySide["0"], 10, 3, 300, 55},
		{"side 1", sideStats.TopKillersBySide["1"], 1, 3, 250, 66},
	} {
		if len(ranking.pilots) != ranking.count {
			t.Fatalf("%s has %d pilots, want %d", ranking.name, len(ranking.pilots), ranking.count)
		}
		top := ranking.pilots[0]
		if top.CharacterID != 10001 || top.Kills != ranking.kills || top.IskDestroyed != ranking.value ||
			top.CorporationID == nil || *top.CorporationID != ranking.corp || top.AllianceID == nil || *top.AllianceID != 77 {
			t.Errorf("%s winner = %+v", ranking.name, top)
		}
		// Twelve pilots tie at the cutoff. The ranking promises a score order
		// and a limit, with no secondary character-ID order among equal scores.
		seen := map[int32]bool{}
		for _, p := range ranking.pilots[1:] {
			if p.CharacterID < 101 || p.CharacterID > 112 || seen[p.CharacterID] || p.Kills != 1 || p.IskDestroyed != 100 || p.AllianceID != nil {
				t.Errorf("%s tied pilot = %+v", ranking.name, p)
			}
			seen[p.CharacterID] = true
		}
	}
}
