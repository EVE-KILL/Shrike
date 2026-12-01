package api

import (
	"context"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestDashboardTopListsPreserveRankingAggregationAndMissingNames(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_dashboard_top_")
	_, err := pool.Exec(ctx, `
		INSERT INTO inv_types(type_id,name) SELECT 1000+n,'Type '||n FROM generate_series(1,12)n WHERE n NOT IN (1,11);
		INSERT INTO corporations(corporation_id,name,ticker) SELECT 1000+n,'Corp '||n,'C'||n FROM generate_series(1,12)n WHERE n NOT IN (1,11);
		INSERT INTO alliances(alliance_id,name,ticker) SELECT 1000+n,'Alliance '||n,'A'||n FROM generate_series(1,12)n WHERE n NOT IN (1,11);
		INSERT INTO stats_breakdowns(entity_type,entity_id,dim_category,dim_id,period_type,period_start,kills,losses,isk_destroyed,isk_lost)
		SELECT entity_type,9999,category,1000+n,period_type,day,
		       CASE WHEN n<=3 THEN 100 ELSE 100-n END,
		       CASE WHEN n>=10 THEN 12 ELSE n END,100,200
		FROM generate_series(1,12)n
		CROSS JOIN (VALUES (1::smallint),(2::smallint)) entities(entity_type)
		CROSS JOIN (VALUES (0::smallint),(1::smallint),(21::smallint),(22::smallint)) categories(category)
		CROSS JOIN (VALUES (2::smallint,DATE '2020-01-01'),(2::smallint,DATE '2021-01-01'),
		                   (0::smallint,CURRENT_DATE),(0::smallint,DATE '2000-01-01')) periods(period_type,day);`)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{entityPageCorporation, entityPageAlliance} {
		entityType, _ := entityPageStatsType(kind)
		for _, window := range []string{entityPageDaysWindow(0), "30d"} {
			t.Run(kind+"/"+window, func(t *testing.T) {
				result, err := loadEntityDashboardStats(ctx, pool, kind, entityType, 9999, 0, window)
				if err != nil {
					t.Fatal(err)
				}
				factor := int64(1)
				if window == entityPageDaysWindow(0) {
					factor = 2
				}
				for _, list := range []string{"topShipsUsed", "topShipsLost", "diesToCorporations", "diesToAlliances"} {
					rows := result[list].([]map[string]any)
					if len(rows) != 10 {
						t.Fatalf("%s returned %d rows", list, len(rows))
					}
					for index, row := range rows {
						idKey, nameKey := "id", "name"
						if list == "topShipsUsed" || list == "topShipsLost" {
							idKey, nameKey = "ship_type_id", "ship_name"
						}
						n := int64(index + 1)
						count := int64(100) - n
						if list == "topShipsUsed" {
							if n <= 3 {
								count = 100
							}
						} else {
							if index < 3 {
								n, count = int64(10+index), 12
							} else {
								n, count = int64(12-index), int64(12-index)
							}
						}
						if int64OrZero(row[idKey]) != 1000+n || int64OrZero(row["count"]) != factor*count {
							t.Fatalf("%s[%d]=%v, want id=%d count=%d", list, index, row, 1000+n, factor*count)
						}
						if (n == 1 || n == 11) && row[nameKey] != "Unknown" {
							t.Fatalf("missing name changed ranking or fallback: %v", row)
						}
					}
				}
			})
		}
	}
}

func TestDashboardPageProjectsOnlyRenderedData(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_dashboard_page_")
	_, err := pool.Exec(ctx, `
		INSERT INTO stats(entity_type,entity_id,period_type,period_start,kills,losses,solo_kills,solo_losses,sum_attacker_count,damage_dealt,damage_taken)
		SELECT kind,99,0,current_date,6,2,3,1,7,23,11 FROM generate_series(0,2) kind;
		INSERT INTO stats_breakdowns(entity_type,entity_id,period_type,period_start,dim_category,dim_id,kills,losses,isk_lost)
		SELECT kind,99,0,current_date,category,123,7,3,11.50 FROM generate_series(0,2) kind CROSS JOIN unnest(ARRAY[0,1,21,22]) category;
		INSERT INTO killmails(killmail_id,killmail_hash,killmail_time,solar_system_id,victim_character_id) VALUES
		(1,'one', (current_date-2) + time '12:00', 30000142, 99),
		(2,'two', (current_date-1) + time '12:00', 30000142, 99),
		(3,'old', (current_date-100) + time '18:00', 30000142, 99);
		INSERT INTO killmail_attackers(killmail_id,killmail_time,attacker_index,character_id,corporation_id,alliance_id)
		SELECT killmail_id,killmail_time,0,99,123,456 FROM killmails
		UNION ALL SELECT 1,killmail_time,1,99,123,456 FROM killmails WHERE killmail_id=1
		UNION ALL SELECT 1,killmail_time,2,98,321,654 FROM killmails WHERE killmail_id=1;
	`)
	if err != nil {
		t.Fatal(err)
	}
	db := &dashboardCountingDB{Database: pool}
	reader := NewHomepageReader(db)
	for _, kind := range []string{entityPageCharacter, entityPageCorporation, entityPageAlliance} {
		full, err := reader.EntityDashboard(ctx, kind, 99, 90)
		if err != nil {
			t.Fatal(err)
		}
		db.count.Store(0)
		page, err := reader.EntityDashboardForPage(ctx, kind, 99, 90)
		if err != nil {
			t.Fatal(err)
		}
		if db.count.Load() != 5 {
			t.Fatalf("%s page executed %d queries", kind, db.count.Load())
		}
		if len(full.TopShipsUsed) != 1 || len(full.TopShipsLost) != 1 || len(full.DiesToCorporations) != 1 || len(full.DiesToAlliances) != 1 {
			t.Fatalf("%s full dashboard rankings missing: %+v", kind, full)
		}
		if kind == entityPageCharacter {
			if len(page.HeatMap) != 24 || page.HeatMap["12"] != 3 || page.HeatMap["18"] != 0 || page.Stats.ActiveTimezone != "EUTZ" || page.Stats.BlobFactor != 1.17 || len(page.FliesWithCorporations) != 1 || len(page.FliesWithAlliances) != 1 {
				t.Fatalf("character page activity or fleet changed: %+v", page)
			}
			full.TopShipsUsed, full.TopShipsLost = []EntityShipEntry{}, []EntityShipEntry{}
		}
		if !reflect.DeepEqual(full, page) {
			t.Fatalf("%s dashboard page lost displayed data: %+v vs %+v", kind, full, page)
		}
	}
	raw, err := loadEntityDashboardStats(ctx, pool, entityPageCharacter, 0, 99, 90, "90d")
	if err != nil {
		t.Fatal(err)
	}
	got := raw["activity"].(map[string]any)
	var kills, losses int64
	for _, day := range got["kills"].([][]int64) {
		kills += day[12]
	}
	for _, day := range got["losses"].([][]int64) {
		losses += day[12]
	}
	stats := raw["stats"].(map[string]any)
	if kills != 3 || losses != 2 || int64OrZero(stats["damage_dealt"]) != 23 || int64OrZero(stats["damage_taken"]) != 11 || float64OrZero(raw["diesToCorporations"].([]map[string]any)[0]["isk_value"]) != 11.50 {
		t.Fatalf("public API lost activity, damage or ISK detail: %v", raw)
	}
}

type dashboardCountingDB struct {
	Database
	count atomic.Int32
}

func (db *dashboardCountingDB) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	db.count.Add(1)
	return db.Database.Query(ctx, query, args...)
}
