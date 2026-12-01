package graph

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestISOTimestampMatchesJavaScriptShape(t *testing.T) {
	got := isoTimestamp(time.Date(2026, 7, 26, 12, 34, 56, 789_999_999, time.FixedZone("offset", 2*60*60)))
	if got != "2026-07-26T10:34:56.789Z" {
		t.Fatalf("isoTimestamp() = %q, want JavaScript Date.toISOString shape", got)
	}
}

func TestConcurrentIngestDoesNotRaceMERGE(t *testing.T) {
	url := os.Getenv("TEST_MEMGRAPH_URL")
	if url == "" {
		t.Skip("TEST_MEMGRAPH_URL is not set")
	}
	ctx := context.Background()
	client, err := Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = client.Clear(ctx)
		_ = client.Close(ctx)
	})
	if err := client.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	if err := client.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}

	const jobs = 20
	start := make(chan struct{})
	errs := make(chan error, jobs)
	var wg sync.WaitGroup
	for i := 0; i < jobs; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs <- client.Ingest(ctx, Killmail{
				KillmailID:   int64(10_000 + i),
				KillmailTime: time.Date(2026, 8, 30, 12, 0, i, 0, time.UTC),
				Characters: []Character{
					{ID: 10, CorporationID: 100, AllianceID: 1000},
					{ID: 20, CorporationID: 200, AllianceID: 2000},
				},
				FlewWith: []FlewWithEdge{{Lo: 10, Hi: 20}},
			})
		}(i)
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	rows, err := client.Read(ctx, `
		MATCH (a:Character {id: 10})-[r:FLEW_WITH]->(b:Character {id: 20})
		RETURN count(a) AS characters, count(r) AS relationships,
		       max(r.weight) AS weight`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0]["characters"] != int64(1) ||
		rows[0]["relationships"] != int64(1) || rows[0]["weight"] != int64(jobs) {
		t.Fatalf("concurrent merge result = %#v, want one pair, one edge, weight %d", rows, jobs)
	}
}

func TestNullableTimeUsesCanonicalISOString(t *testing.T) {
	if got := nullableTime(time.Time{}); got != nil {
		t.Fatalf("nullableTime(zero) = %#v, want nil", got)
	}
	got := nullableTime(time.Date(2026, 7, 26, 12, 34, 56, 0, time.UTC))
	if got != "2026-07-26T12:34:56.000Z" {
		t.Fatalf("nullableTime() = %#v, want fixed millisecond precision", got)
	}
}

func TestIngestIsIdempotentAndPreservesNewestAffiliation(t *testing.T) {
	url := os.Getenv("TEST_MEMGRAPH_URL")
	if url == "" {
		t.Skip("TEST_MEMGRAPH_URL is not set")
	}
	ctx := context.Background()
	client, err := Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = client.Clear(ctx)
		_ = client.Close(ctx)
	})
	if err := client.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	if err := client.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	newer := Killmail{
		KillmailID:    200,
		KillmailTime:  now.Add(-time.Hour),
		SolarSystemID: 30_000_001,
		Characters: []Character{
			{ID: 10, CorporationID: 100, AllianceID: 1000},
			{ID: 20, CorporationID: 200, AllianceID: 2000},
		},
		FlewWith: []FlewWithEdge{{Lo: 10, Hi: 20}},
		Killed: []KilledEdge{{
			AttackerID: 10, VictimID: 20, IskDestroyed: 42, FinalBlows: 1,
		}},
	}
	if err := client.Ingest(ctx, newer); err != nil {
		t.Fatal(err)
	}
	if err := client.Ingest(ctx, newer); err != nil {
		t.Fatal(err)
	}

	older := newer
	older.KillmailID = 199
	// ESI timestamps only have second precision. The killmail id is the stable
	// tie-breaker when two observations at the same time disagree.
	older.KillmailTime = newer.KillmailTime
	older.Characters = []Character{
		{ID: 10, CorporationID: 999, AllianceID: 9999},
		{ID: 20, CorporationID: 200, AllianceID: 2000},
	}
	if err := client.Ingest(ctx, older); err != nil {
		t.Fatal(err)
	}
	leftAlliance := Killmail{
		KillmailID:   201,
		KillmailTime: newer.KillmailTime.Add(time.Second),
		Characters: []Character{{
			ID: 30, CorporationID: 100,
		}},
	}
	if err := client.Ingest(ctx, leftAlliance); err != nil {
		t.Fatal(err)
	}

	rows, err := client.Read(ctx, `
		MATCH (a:Character {id: 10})-[f:FLEW_WITH]->(b:Character {id: 20})
		MATCH (a)-[k:KILLED]->(b)
		MATCH (corp:Corporation {id: 100})
		RETURN a.corporation_id AS corp, a.alliance_id AS alliance,
		       corp.alliance_id AS corp_alliance,
		       f.weight AS flew, k.weight AS killed, k.isk_destroyed AS isk`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("relationship rows = %d, want 1", len(rows))
	}
	row := rows[0]
	if row["corp"] != int64(100) || row["alliance"] != int64(1000) {
		t.Errorf("affiliation = (%v, %v), want newest (100, 1000)", row["corp"], row["alliance"])
	}
	if row["corp_alliance"] != nil {
		t.Errorf("corporation alliance = %v, want cleared affiliation", row["corp_alliance"])
	}
	if row["flew"] != int64(2) || row["killed"] != int64(2) || row["isk"] != float64(84) {
		t.Errorf("aggregates = flew %v killed %v isk %v, want 2, 2, 84", row["flew"], row["killed"], row["isk"])
	}

	markers, err := client.Read(ctx, `MATCH (k:Killmail) RETURN count(k) AS count`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(markers) != 1 || markers[0]["count"] != int64(3) {
		t.Fatalf("killmail markers = %#v, want count 3", markers)
	}

	indexes, err := client.Read(ctx, `SHOW INDEX INFO`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(indexes) < 9 {
		t.Errorf("indexes = %d, want at least 9 node and edge indexes", len(indexes))
	}
	for _, label := range nodeLabels {
		found := false
		for _, index := range indexes {
			properties, ok := index["property"].([]any)
			if index["label"] == label && index["index type"] == "label+property" &&
				ok && len(properties) == 1 && properties[0] == "id" {
				found = true
			}
		}
		if !found {
			t.Errorf("%s.id has no explicit lookup index", label)
		}
	}
	// A uniqueness constraint alone used to let every ingest scan all graph
	// nodes. Check the real planner, not just the schema declarations.
	plan, err := client.Read(ctx, `EXPLAIN MERGE (k:Killmail {id: $id}) RETURN k`, map[string]any{"id": int64(200)})
	if err != nil {
		t.Fatal(err)
	}
	indexed := false
	for _, step := range plan {
		text, _ := step["QUERY PLAN"].(string)
		if strings.Contains(text, "ScanAll (k)") {
			t.Errorf("killmail MERGE still scans the graph: %s", text)
		}
		if strings.Contains(text, "ScanAllByLabelProperties") && strings.Contains(text, "k :Killmail {id}") {
			indexed = true
		}
	}
	if !indexed {
		t.Errorf("killmail MERGE does not use its id index: %#v", plan)
	}
	if err := client.EnsureSchema(ctx); err != nil {
		t.Fatalf("reapplying the schema is not idempotent: %v", err)
	}
	constraints, err := client.Read(ctx, `SHOW CONSTRAINT INFO`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(constraints) < 5 {
		t.Errorf("constraints = %d, want at least 5 id uniqueness constraints", len(constraints))
	}

	stale := Killmail{
		KillmailID:   100,
		KillmailTime: now.AddDate(0, 0, -RetentionDays-1),
		Characters: []Character{
			{ID: 40, CorporationID: 400, AllianceID: 4000},
			{ID: 50, CorporationID: 500, AllianceID: 5000},
		},
		FlewWith: []FlewWithEdge{{Lo: 40, Hi: 50}},
	}
	if err := client.Ingest(ctx, stale); err != nil {
		t.Fatal(err)
	}
	purged, err := client.Purge(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if purged.ByType["FLEW_WITH"] != 1 || purged.Killmails != 1 {
		t.Errorf("purge = %#v, want one stale edge and marker", purged)
	}
	if purged.Orphans < 2 {
		t.Errorf("purged orphans = %d, want stale nodes removed", purged.Orphans)
	}
}
