package workers

import (
	"context"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestAffiliationCandidateQueryPreservesPriorityAndBoundaries(t *testing.T) {
	if os.Getenv("TEST_DATABASE_URL") == "" {
		t.Skip("requires explicit test database")
	}
	ctx := context.Background()
	// Keep the temporary table and the worker's reads on the same connection.
	cfg := testPool(t).Config()
	cfg.MaxConns = 1
	cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeCacheStatement
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	_, err = pool.Exec(ctx, `CREATE TEMP TABLE characters(character_id int,updated_at timestamptz,last_active timestamptz,deleted bool);
        INSERT INTO characters VALUES
        (1,NULL,NULL,false), (2,NULL,'2026-09-01',false),
        (3,'2026-08-01',NULL,false),(4,'2026-08-01','2026-09-01',false),
        (5,'2026-09-01',NULL,false),(6,'2026-08-01',NULL,true),
        (7,'2026-08-01','2025-09-06',false),(8,'2026-08-01','2025-09-05',NULL),
        (0,NULL,NULL,false),(-1,NULL,NULL,false),(9,'2026-08-01',NULL,false);
        CREATE INDEX affiliation_test_active_due_idx ON characters(last_active,updated_at ASC NULLS FIRST,character_id)
        WHERE deleted IS NOT TRUE AND character_id>0 AND last_active IS NOT NULL;`)
	if err != nil {
		t.Fatal(err)
	}
	activeSince := time.Date(2025, 9, 6, 0, 0, 0, 0, time.UTC)
	staleBefore := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	for _, active := range []bool{false, true} {
		predicate := "last_active IS NULL OR last_active < $1"
		if active {
			predicate = "last_active IS NOT NULL AND last_active >= $1"
		}
		for _, limit := range []int{1, 2, 3, 100} {
			rows, err := pool.Query(ctx, "SELECT character_id FROM characters WHERE deleted IS NOT TRUE AND character_id>0 AND ("+predicate+") AND (updated_at IS NULL OR updated_at<$2) ORDER BY updated_at ASC NULLS FIRST,character_id LIMIT $3", activeSince, staleBefore, limit)
			if err != nil {
				t.Fatal(err)
			}
			old, err := pgx.CollectRows(rows, pgx.RowTo[int32])
			if err != nil {
				t.Fatal(err)
			}
			got, err := affiliationCandidates(ctx, &Deps{Pool: pool}, activeSince, staleBefore, active, limit)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(old, got) {
				t.Fatalf("%s limit %d: old=%v new=%v", predicate, limit, old, got)
			}
		}
		var prepared bool
		err := pool.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM pg_prepared_statements WHERE statement = $1)", affiliationCandidateQuery(predicate)).Scan(&prepared)
		if err != nil || prepared {
			t.Fatalf("active=%v candidate query has a named prepared statement: %v (err %v)", active, prepared, err)
		}
	}
}
