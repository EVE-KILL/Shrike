package api

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eve-kill/shrike/internal/graph"
)

func TestOrganizationSharedEnemiesUsesRequestedVictims(t *testing.T) {
	url := os.Getenv("TEST_MEMGRAPH_URL")
	if url == "" {
		t.Skip("TEST_MEMGRAPH_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	client, err := graph.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close(ctx)
	if err := client.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	// Use a private range so other organizations on a shared test graph cannot
	// contribute KILLED edges to these enemies.
	base := time.Now().UnixNano() / 1000
	params := map[string]any{"base": base}
	defer func() {
		_, err := client.Read(ctx, `MATCH (n:OrganizationIntelFixture {test: $base}) DETACH DELETE n`, params)
		if err != nil {
			t.Error(err)
		}
	}()
	_, err = client.Read(ctx, `
  CREATE (e:Character:OrganizationIntelFixture {test:$base,corporation_id:$base+1,alliance_id:$base+11}),
         (f:Character:OrganizationIntelFixture {test:$base,corporation_id:$base+2,alliance_id:$base+12}),
         (a:Character:OrganizationIntelFixture {test:$base,corporation_id:$base+3,alliance_id:$base+13}),
         (b:Character:OrganizationIntelFixture {test:$base,corporation_id:$base+3,alliance_id:$base+13}),
         (self:Character:OrganizationIntelFixture {test:$base,corporation_id:$base,alliance_id:$base+10}),
         (unknown:Character:OrganizationIntelFixture {test:$base}),
         (a)-[:KILLED {weight:12}]->(e),(b)-[:KILLED {weight:8}]->(e),
         (a)-[:KILLED {weight:19}]->(f),(self)-[:KILLED {weight:40}]->(f),
         (unknown)-[:KILLED {weight:40}]->(f)`, params)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		prop string
		id   int64
	}{{"corporation_id", base}, {"alliance_id", base + 10}} {
		query := fmt.Sprintf(organizationSharedEnemiesSQL, tc.prop)
		args := map[string]any{"id": tc.id, "enemies": []int64{tc.id + 2, tc.id + 1, tc.id + 1}}
		got, err := client.Read(ctx, query, args)
		want := []map[string]any{{"enemy": tc.id + 1, "other": tc.id + 3, "kills": int64(20)}}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s shared enemies = %#v, %v; want %#v", tc.prop, got, err, want)
		}
		plan, err := client.Read(ctx, "EXPLAIN "+query, args)
		if err != nil {
			t.Fatal(err)
		}
		var steps []string
		for _, row := range plan {
			step, _ := row["QUERY PLAN"].(string)
			steps = append(steps, step)
		}
		indexedVictim := slices.ContainsFunc(steps, func(s string) bool {
			return strings.Contains(s, "ScanAllByLabelPropert") && strings.Contains(s, "vic :Character {"+tc.prop+"}")
		})
		if !indexedVictim || slices.ContainsFunc(steps, func(s string) bool { return strings.Contains(s, "ScanAll") && strings.Contains(s, "atk") }) {
			t.Fatalf("shared-enemy traversal lacks an indexed victim anchor: %v", steps)
		}
		args["enemies"] = []int64{}
		got, err = client.Read(ctx, query, args)
		if err != nil || len(got) != 0 {
			t.Fatalf("empty roster returned %v, %v", got, err)
		}
	}
}

type organizationEnemyRead struct {
	sharedRows []map[string]any
	attempted  bool
}

func (g *organizationEnemyRead) Read(_ context.Context, query string, _ map[string]any) ([]map[string]any, error) {
	if strings.Contains(query, "UNWIND $enemies") {
		g.attempted = true
		if g.sharedRows == nil {
			return nil, fmt.Errorf("shared enemies unavailable")
		}
		return g.sharedRows, nil
	}
	if strings.Contains(query, "WITH vic.") && strings.Contains(query, "RETURN other, kills, isk") {
		return []map[string]any{{"other": int64(10), "kills": int64(250)}, {"other": int64(11), "kills": int64(100)}}, nil
	}
	return nil, nil
}

func TestOrganizationIntelRetainsFallbackOnSharedEnemyFailure(t *testing.T) {
	for _, kind := range []string{"corporation", "alliance"} {
		g := new(organizationEnemyRead)
		got := loadOrganizationGraphIntel(t.Context(), Options{Graph: g}, kind, 1)
		if !g.attempted || !reflect.DeepEqual(got, emptyOrganizationIntel(kind)) {
			t.Fatalf("%s intel fallback = %#v, shared read attempted=%v", kind, got, g.attempted)
		}
	}
}

func TestOrganizationIntelRanksAlliesByCappedSharedKills(t *testing.T) {
	for _, kind := range []string{"corporation", "alliance"} {
		g := &organizationEnemyRead{sharedRows: []map[string]any{
			{"other": int64(20), "enemy": int64(10), "kills": int64(400)},
			{"other": int64(22), "enemy": int64(10), "kills": int64(199)},
			{"other": int64(21), "enemy": int64(10), "kills": int64(210)},
			{"other": int64(21), "enemy": int64(11), "kills": int64(90)},
		}}
		got := loadOrganizationGraphIntel(t.Context(), Options{Graph: g, DB: graphSchemaDB{}}, kind, 1)
		allies := got["allies"].([]map[string]any)
		if len(allies) != 2 || allies[0]["id"] != int64(21) || allies[0]["shared_enemy_kills"] != int64(300) ||
			allies[1]["id"] != int64(20) || allies[1]["shared_enemy_kills"] != int64(250) {
			t.Fatalf("%s ranked allies = %v", kind, allies)
		}
		enemies := got["enemies"].([]map[string]any)
		if len(enemies) != 2 || enemies[0]["id"] != int64(10) || enemies[1]["id"] != int64(11) {
			t.Fatalf("%s ranked enemies = %v", kind, enemies)
		}
	}
}
