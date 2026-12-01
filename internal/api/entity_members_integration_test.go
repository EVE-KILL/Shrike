package api

import (
	"fmt"
	"testing"
)

func TestEntityMembersPageKeepsCountsOrderAndFilters(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_member_cards_")
	_, err := pool.Exec(ctx, `
		INSERT INTO characters(character_id, name, corporation_id, alliance_id, security_status, last_active, deleted)
		SELECT n, 'Pilot '||to_char(n,'FM000'), CASE WHEN n<=105 THEN 501 ELSE 502 END,
		       601, CASE WHEN n=1 THEN NULL ELSE n-110 END,
		       CASE WHEN n=2 THEN NULL ELSE now()-(n+0.5)*interval '1 day' END, n=105
		FROM generate_series(1,110)n;
		INSERT INTO characters(character_id,name,corporation_id,alliance_id) VALUES(999,'Outsider',503,602);
		INSERT INTO stats(entity_type,entity_id,period_type,period_start,kills,losses)
		VALUES (0,101,0,CURRENT_DATE-90,4,2),(0,101,0,CURRENT_DATE,1,7),
		       (0,101,0,CURRENT_DATE-91,100,100),(0,101,1,CURRENT_DATE,100,100);`)
	if err != nil {
		t.Fatal(err)
	}
	reader := NewHomepageReader(pool)
	for _, test := range []struct {
		kind        string
		id          int64
		page        int
		sort        string
		activity    int
		corporation int64
		total       int64
		count       int
		first, last int64
	}{
		{entityPageCorporation, 501, 2, "name", 0, 0, 105, 5, 101, 105},
		{entityPageAlliance, 601, 2, "name", 0, 0, 110, 10, 101, 110},
		{entityPageAlliance, 601, 1, "name", 0, 502, 5, 5, 106, 110},
		{entityPageAlliance, 601, 1, "last_active", 30, 501, 28, 28, 1, 29},
		{entityPageCorporation, 501, 2, "last_active", 0, 0, 105, 5, 102, 2},
		// The initial ranking uses raw security_status NULLS LAST. The
		// existing final projection displays NULL as zero and sorts that page.
		{entityPageCorporation, 501, 2, "security_status", 0, 0, 105, 5, 1, 2},
		{entityPageCorporation, 501, 200, "name", 0, 0, 105, 0, 0, 0},
		{entityPageAlliance, 601, 1, "name", 0, 503, 0, 0, 0, 0},
	} {
		t.Run(fmt.Sprintf("%s/%d/%d/%s/%d/%d", test.kind, test.id, test.page, test.sort, test.activity, test.corporation), func(t *testing.T) {
			got, err := reader.EntityMembers(ctx, test.kind, test.id, test.page, test.sort, test.activity, test.corporation)
			if err != nil {
				t.Fatal(err)
			}
			if got.Total != test.total || got.Page != test.page || got.Limit != 100 || got.Members == nil || len(got.Members) != test.count {
				t.Fatalf("total=%d page=%d limit=%d rows=%d", got.Total, got.Page, got.Limit, len(got.Members))
			}
			if test.count == 0 {
				return
			}
			if got.Members[0].CharacterID != test.first || got.Members[test.count-1].CharacterID != test.last {
				t.Fatalf("wrong page boundaries: first=%d last=%d", got.Members[0].CharacterID, got.Members[test.count-1].CharacterID)
			}
			for _, m := range got.Members {
				if test.kind == entityPageCorporation && m.CorporationID != 0 || test.kind == entityPageAlliance && m.CorporationID == 0 {
					t.Fatalf("wrong corporation projection for %s: %+v", test.kind, m)
				}
				if m.CharacterID == 101 && (m.Kills90D != 5 || m.Losses90D != 9) {
					t.Fatalf("incorrect inclusive 90-day totals: %+v", m)
				}
			}
		})
	}
}
