package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

func TestEntityCampaignCardsMatchPublicListingWithoutCountsQuery(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_entity_campaigns_")
	_, err := pool.Exec(ctx, `
		INSERT INTO characters(character_id, name, corporation_id, alliance_id) VALUES(101,'Pilot',202,303);
		INSERT INTO corporations(corporation_id, name, ticker, alliance_id) VALUES(202,'Corp','CORP',303);
		INSERT INTO alliances(alliance_id, name, ticker) VALUES(303,'Alliance','ALL');
		INSERT INTO campaigns(campaign_id,name,created_by_character_id,status,visibility,start_time,created_at)
		SELECT 'campaign-'||n,'Campaign '||n,101,n%3,CASE WHEN n=28 THEN 1 WHEN n=29 THEN 2 ELSE 0 END,
		       TIMESTAMPTZ '2022-01-01', TIMESTAMPTZ '2022-01-01'+n*interval '1 hour' FROM generate_series(1,29)n;
		INSERT INTO campaign_sides(campaign_id,side_index,name) SELECT campaign_id,0,'Blue' FROM campaigns;
		INSERT INTO campaign_side_entities(campaign_id,side_index,entity_type,entity_id) SELECT 'campaign-'||n,0,
			n%3,CASE n%3 WHEN 0 THEN 101 WHEN 1 THEN 202 ELSE 303 END FROM generate_series(1,29)n;`)
	if err != nil {
		t.Fatal(err)
	}
	db := &killboardCountingDB{Database: pool}
	reader := NewHomepageReader(db)
	public := New(Options{DB: pool}).Site()
	for _, test := range []struct {
		kind  string
		id    int64
		page  int
		total int
	}{
		{entityPageCharacter, 101, 1, 27},
		{entityPageCharacter, 101, 2, 27},
		{entityPageCorporation, 202, 1, 18},
		{entityPageAlliance, 303, 1, 9},
		{entityPageAlliance, 999, 1, 0},
		{entityPageCharacter, 101, 1000000, 27},
	} {
		t.Run(fmt.Sprintf("%s/%d/%d", test.kind, test.id, test.page), func(t *testing.T) {
			target := fmt.Sprintf("https://eve-kill.com/api/campaigns?entityType=%s&entityId=%d&page=%d", test.kind, test.id, test.page)
			rr := httptest.NewRecorder()
			public.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, target, nil))
			var want struct {
				EntityCampaignsData
				Total  int            `json:"total"`
				Counts map[string]int `json:"counts"`
			}
			if err := json.Unmarshal(rr.Body.Bytes(), &want); err != nil || rr.Code != 200 {
				t.Fatalf("public campaign listing: status=%d error=%v", rr.Code, err)
			}
			if want.Total != test.total || want.Counts == nil || want.Counts["private"] != 0 || want.Counts["active"]+want.Counts["archived"] != test.total {
				t.Fatalf("wrong public campaign counts: %+v", want)
			}
			before := db.queries
			got, err := reader.EntityCampaigns(ctx, test.kind, test.id, test.page)
			if err != nil {
				t.Fatal(err)
			}
			// The HTTP serializer formats dates in UTC with milliseconds.
			// The page reader keeps pgx's timestamp representation.
			for i := range got.Campaigns {
				at, err := time.Parse(time.RFC3339Nano, got.Campaigns[i].StartTime)
				if err != nil {
					t.Fatal(err)
				}
				got.Campaigns[i].StartTime = at.UTC().Format("2006-01-02T15:04:05.000Z")
			}
			if db.queries-before != 1 || !reflect.DeepEqual(got, want.EntityCampaignsData) {
				t.Fatalf("in-process page queried %d times or differed from public listing", db.queries-before)
			}
		})
	}
}
