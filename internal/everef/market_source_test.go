package everef

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eve-kill/shrike/internal/migrate"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Replacing the order snapshot truncates the table. Give this test its own
// loopback database so the public API and other importer fixtures can run concurrently.
func marketTestDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires explicit disposable TEST_DATABASE_URL")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil || (cfg.ConnConfig.Host != "127.0.0.1" && cfg.ConnConfig.Host != "localhost") {
		t.Fatal("market snapshot test requires a loopback database")
	}
	ctx := context.Background()
	admin, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	name := "shrike_market_" + strings.ToLower(rand.Text())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			t.Error(err)
		}
	})
	cfg = cfg.Copy()
	cfg.ConnConfig.Database = name
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := migrate.Apply(ctx, pool); err != nil {
		t.Fatal(err)
	}
	return pool
}

type marketTransport func(*http.Request) (*http.Response, error)

func (f marketTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func marketReply(payload []byte, etag string, modified time.Time) *http.Response {
	h := make(http.Header)
	if etag != "" {
		h.Set("ETag", etag)
	}
	h.Set("Last-Modified", modified.UTC().Format(http.TimeFormat))
	return &http.Response{StatusCode: 200, Header: h, ContentLength: int64(len(payload)), Body: io.NopCloser(bytes.NewReader(payload))}
}

func marketFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestMarketHistoryHashesActualBytesAndPublishesAtomically(t *testing.T) {
	pool := marketTestDB(t)
	ctx := context.Background()
	const day = "2026-07-20"
	const path = "/market-history/2026/market-history-2026-07-20.csv.bz2"
	original := marketFixture(t, "market-history-2026-07-20.csv.bz2")
	corrected := marketFixture(t, "market-history-correction.csv.bz2")
	if len(original) != len(corrected) {
		t.Fatal("correction must have the same encoded length")
	}
	stamp := time.Date(2026, 7, 21, 0, 0, 0, 0, time.UTC)
	body := original
	remoteTag := ""
	fakeLength := int64(-1)
	conditional := ""
	client := &Client{HTTP: &http.Client{Transport: marketTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method != "GET" || req.Header.Get("Accept-Encoding") != "identity" {
			t.Errorf("unexpected request %s %v", req.Method, req.Header)
		}
		conditional = req.Header.Get("If-None-Match")
		res := marketReply(body, remoteTag, stamp)
		if fakeLength != -1 {
			res.ContentLength = fakeLength
		}
		return res, nil
	})}}
	_, err := pool.Exec(ctx, `INSERT INTO market_source_files(source_path,dataset,size_bytes,source_last_modified,rows_imported,file_time)
	VALUES($1,'market-history',$2,$3,0,$4)`, path, len(original), stamp, day)
	if err != nil {
		t.Fatal(err)
	}
	run := func() (Result, error) { return ImportMarketHistoryDay(ctx, pool, client, day, false) }
	checkState := func(payload []byte, price float64) {
		t.Helper()
		var actual float64
		var identity string
		var size, rows int
		err := pool.QueryRow(ctx, `SELECT h.average,s.etag,s.size_bytes,s.rows_imported FROM market_region_history h JOIN market_source_files s ON s.source_path=$1
			WHERE h.date=$2 AND h.region_id=10000002 AND h.type_id=34`, path, day).Scan(&actual, &identity, &size, &rows)
		if err != nil || actual != price || identity != fmt.Sprintf("sha256:%x", sha256.Sum256(payload)) || size != len(payload) || rows != 7 {
			t.Fatalf("price=%v identity=%q size=%d rows=%d err=%v", actual, identity, size, rows, err)
		}
	}
	if res, err := run(); err != nil || res.Rows != 7 || conditional != "" {
		t.Fatalf("legacy bookmark: result=%+v conditional=%q err=%v", res, conditional, err)
	}
	checkState(original, 5.50)
	before, err := readMarketBookmark(ctx, pool, path)
	if err != nil {
		t.Fatal(err)
	}
	stamp = stamp.Add(time.Hour)
	remoteTag = `W/"weak"`
	if res, err := run(); err != nil || res.Skipped != 1 || conditional != "" {
		t.Fatalf("unchanged archive: %+v %v", res, err)
	}
	after, err := readMarketBookmark(ctx, pool, path)
	if err != nil || !before.matches(after) {
		t.Fatalf("skip changed bookmark: %v", err)
	}

	body = corrected[:len(corrected)-3]
	fakeLength = int64(len(corrected))
	if _, err := run(); err == nil {
		t.Fatal("accepted a partial download")
	}
	checkState(original, 5.50)
	fakeLength = -1
	if _, err := run(); err == nil {
		t.Fatal("accepted a truncated bzip2 archive")
	}
	checkState(original, 5.50)

	body = corrected
	if _, err := pool.Exec(ctx, `ALTER TABLE market_region_history ADD CHECK(type_id<>34 OR average<>5.56)`); err != nil {
		t.Fatal(err)
	}
	if _, err := run(); err == nil {
		t.Fatal("expected data replacement to fail")
	}
	checkState(original, 5.50)
	if _, err := pool.Exec(ctx, `ALTER TABLE market_region_history DROP CONSTRAINT market_region_history_check`); err != nil {
		t.Fatal(err)
	}
	if res, err := run(); err != nil || res.Rows != 7 {
		t.Fatalf("retry corrected archive: %+v %v", res, err)
	}
	checkState(corrected, 5.56)
	// The same logical CSV can have a different compressed representation.
	body = bytes.Clone(corrected)
	body[3] = '1'
	if res, err := run(); err != nil || res.Rows != 7 {
		t.Fatalf("recompressed archive: %+v %v", res, err)
	}
	checkState(body, 5.56)

	// A slower writer fetched an earlier source than the writer that wins the
	// publication lock. It must revalidate instead of restoring the older day.
	ready, release := make(chan struct{}), make(chan struct{})
	var attempts atomic.Int32
	slow := &Client{HTTP: &http.Client{Transport: marketTransport(func(req *http.Request) (*http.Response, error) {
		if attempts.Add(1) == 1 {
			close(ready)
			select {
			case <-release:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
			return marketReply(original, "", stamp), nil
		}
		return marketReply(corrected, "", stamp), nil
	})}}
	timed, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	type outcome struct {
		res Result
		err error
	}
	completed := make(chan outcome, 1)
	go func() {
		res, err := ImportMarketHistoryDay(timed, pool, slow, day, false)
		completed <- outcome{res, err}
	}()
	select {
	case <-ready:
	case <-timed.Done():
		t.Fatal(timed.Err())
	}
	body = corrected
	fast, err := run()
	close(release)
	if err != nil || fast.Rows != 7 {
		t.Fatalf("concurrent write: %+v %v", fast, err)
	}
	slower := <-completed
	if slower.err != nil || slower.res.Skipped != 1 || attempts.Load() != 2 {
		t.Fatalf("concurrent retry: %+v attempts=%d", slower, attempts.Load())
	}
	checkState(corrected, 5.56)
}

func TestMarketOrdersConditionalRequestAndForce(t *testing.T) {
	pool := marketTestDB(t)
	ctx := context.Background()
	data := marketFixture(t, "market-orders-example.v3.csv.bz2")
	stamp := time.Date(2026, 7, 20, 16, 0, 0, 0, time.UTC)
	tag := `"publisher-v1"`
	conditional := ""
	status := 200
	client := &Client{HTTP: &http.Client{Transport: marketTransport(func(req *http.Request) (*http.Response, error) {
		conditional = req.Header.Get("If-None-Match")
		res := marketReply(data, tag, stamp)
		res.StatusCode = status
		return res, nil
	})}}
	run := func(force bool) (Result, error) { return ImportMarketOrders(ctx, pool, client, force) }
	if r, err := run(false); err != nil || r.Rows != 1 || conditional != "" {
		t.Fatalf("initial order book: %+v %v", r, err)
	}
	status = 304
	if r, err := run(false); err != nil || r.Skipped != 1 || conditional != tag {
		t.Fatalf("conditional order book: %+v %v", r, err)
	}
	if _, err := run(true); err == nil || conditional != "" {
		t.Fatal("accepted an unsolicited 304 on a forced import")
	}
	status = 200
	if r, err := run(true); err != nil || r.Rows != 1 || conditional != "" {
		t.Fatalf("forced order book: %+v %v", r, err)
	}
	var snapshot, timeOnRow time.Time
	err := pool.QueryRow(ctx, `SELECT f.file_time,o.snapshot_at FROM market_source_files f CROSS JOIN market_orders o
		WHERE f.source_path=$1 AND o.order_id=70000001`, marketOrdersLatestPath).Scan(&snapshot, &timeOnRow)
	if err != nil || !stamp.Equal(snapshot) || !stamp.Equal(timeOnRow) {
		t.Fatalf("order timestamps: %v %v %v", snapshot, timeOnRow, err)
	}
	status = 404
	if _, err := run(false); err == nil {
		t.Fatal("missing order book unexpectedly succeeded")
	}
	if res, err := ImportMarketHistoryDay(ctx, pool, client, "2026-07-19", false); err != nil || !res.Missing {
		t.Fatalf("missing day: %+v %v", res, err)
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO market_region_history(type_id,region_id,date) VALUES(34,10000002,CURRENT_DATE-365);
		INSERT INTO market_source_files(source_path,dataset,etag,size_bytes,file_time,rows_imported)
			VALUES('/old-day','market-history','"historical"',10,CURRENT_DATE-365,1)`)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := ReconcileMarketHistory(ctx, pool, client, 1, false, nil); err != nil || res.Related != 1 {
		t.Fatalf("history retention: %+v %v", res, err)
	}
	old, err := readMarketBookmark(ctx, pool, "/old-day")
	if err != nil || old.identity != "" {
		t.Fatalf("a removed day still has a validator: %+v %v", old, err)
	}
	orders, err := readMarketBookmark(ctx, pool, marketOrdersLatestPath)
	if err != nil || orders.identity != tag {
		t.Fatalf("history retention affected order book bookmark: %+v %v", orders, err)
	}
}
