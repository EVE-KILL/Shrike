package achievements

import (
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Each pool owns one session so its temporary tables shadow the live tables
// even when Process starts a transaction on a new acquisition.
func temporaryAwardPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	_, err = pool.Exec(t.Context(), `
		CREATE TEMP TABLE entity_achievements (LIKE public.entity_achievements INCLUDING ALL);
		CREATE TEMP TABLE characters (character_id int PRIMARY KEY, achievement_points int);`)
	if err != nil {
		t.Fatal(err)
	}
	return pool
}

func TestFleetAchievementWrite(t *testing.T) {
	pool := temporaryAwardPool(t)
	// Six separate parameters per award used to overflow the protocol limit.
	km := Killmail{Attackers: make([]Attacker, 11_000)}
	for i := range km.Attackers {
		km.Attackers[i].CharacterID = int32(90_000_000 + i)
	}
	n, err := Process(t.Context(), pool, km)
	if err != nil {
		t.Fatal(err)
	}
	var written int64
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM entity_achievements WHERE current_count = 1").Scan(&written); err != nil {
		t.Fatal(err)
	}
	if written != n || written < int64(len(km.Attackers)) {
		t.Fatalf("wrote %d counters for %d awards to %d pilots", written, n, len(km.Attackers))
	}
}

func TestFailedPointSyncRollsBackCounters(t *testing.T) {
	pool := temporaryAwardPool(t)
	const characterID = 90_000_001
	if _, err := pool.Exec(t.Context(), `ALTER TABLE characters ADD CHECK (achievement_points IS NULL);
		INSERT INTO characters VALUES (90000001, NULL)`); err != nil {
		t.Fatal(err)
	}
	_, err := Process(t.Context(), pool, Killmail{Attackers: []Attacker{{CharacterID: characterID}}})
	if err == nil {
		t.Fatal("expected character point update to fail")
	}
	var awards int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM entity_achievements").Scan(&awards); err != nil {
		t.Fatal(err)
	}
	if awards != 0 {
		t.Fatalf("failed point sync committed %d awards; retry would double-count them", awards)
	}
}
