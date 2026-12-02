package everef

import (
	"compress/bzip2"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/eve-kill/shrike/internal/pgbulk"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type marketBookmark struct {
	identity   string
	importedAt time.Time
}

func (mark marketBookmark) matches(other marketBookmark) bool {
	return mark.identity == other.identity && mark.importedAt.Equal(other.importedAt)
}

func readMarketBookmark(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, path string) (marketBookmark, error) {
	var mark marketBookmark
	err := db.QueryRow(ctx, `SELECT COALESCE(etag,''), imported_at FROM market_source_files WHERE source_path=$1`, path).
		Scan(&mark.identity, &mark.importedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return mark, nil
	}
	return mark, err
}

// Only publisher-issued strong ETags may be sent as HTTP validators. A local
// digest is intentionally unquoted, outside the entity-tag syntax.
func strongMarketETag(value string) bool {
	if len(value) < 2 || value[0] != '"' || value[len(value)-1] != '"' {
		return false
	}
	for i := 1; i < len(value)-1; i++ {
		if value[i] < 0x21 || value[i] == '"' || value[i] == 0x7f {
			return false
		}
	}
	return true
}

type marketDownload struct {
	file *os.File
	meta FileMetadata
}

func (d *marketDownload) close() {
	_ = d.file.Close()
	_ = os.Remove(d.file.Name())
}

// downloadMarketFile spools bounded-memory compressed bytes before any database
// connection is acquired for staging. A nil download means the source matched.
func downloadMarketFile(ctx context.Context, client *Client, path, previous string) (*marketDownload, error) {
	url := client.url(path)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("User-Agent", client.UserAgent)
	if strongMarketETag(previous) {
		req.Header.Set("If-None-Match", previous)
	}
	resp, err := client.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusNotModified:
		if req.Header.Get("If-None-Match") != "" {
			return nil, nil
		}
		return nil, fmt.Errorf("GET %s: unexpected HTTP 304 without a validator", url)
	case http.StatusNotFound:
		return nil, fmt.Errorf("%s: %w", url, ErrNotPublished)
	case http.StatusOK:
	default:
		return nil, fmt.Errorf("GET %s: HTTP %d", url, resp.StatusCode)
	}

	file, err := os.CreateTemp("", "shrike-market-*.bz2")
	if err != nil {
		return nil, err
	}
	download := &marketDownload{file: file, meta: responseMetadata(url, resp)}
	digest := sha256.New()
	size, err := io.Copy(io.MultiWriter(file, digest), resp.Body)
	if err != nil {
		download.close()
		return nil, fmt.Errorf("read market snapshot %s: %w", url, err)
	}
	if resp.ContentLength >= 0 && size != resp.ContentLength {
		download.close()
		return nil, fmt.Errorf("read market snapshot %s: got %d bytes, expected %d", url, size, resp.ContentLength)
	}
	download.meta.Size = size
	if !strongMarketETag(download.meta.ETag) {
		download.meta.ETag = fmt.Sprintf("sha256:%x", digest.Sum(nil))
	}
	if download.meta.ETag == previous {
		download.close()
		return nil, nil
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		download.close()
		return nil, err
	}
	return download, nil
}

var errMarketBookmarkChanged = errors.New("market snapshot changed during import")

func importMarketSnapshot(ctx context.Context, pool *pgxpool.Pool, client *Client, path, dataset string, day time.Time, force bool) (Result, error) {
	start := time.Now()
	res := Result{Name: dataset}
	if dataset == marketHistoryDataset {
		res.Name = day.Format(dateLayout)
	}
	for {
		mark, err := readMarketBookmark(ctx, pool, path)
		if err != nil {
			return res, err
		}
		validator := mark.identity
		if force {
			validator = ""
		}
		download, err := downloadMarketFile(ctx, client, path, validator)
		switch {
		case errors.Is(err, ErrNotPublished) && dataset == marketHistoryDataset:
			res.Missing = true
		case err != nil:
			return res, err
		case download == nil:
			current, err := readMarketBookmark(ctx, pool, path)
			if err != nil {
				return res, err
			}
			if !mark.matches(current) {
				continue
			}
			res.Skipped = 1
		default:
			count, err := storeMarketDownload(ctx, pool, path, dataset, day, mark, download)
			download.close()
			if errors.Is(err, errMarketBookmarkChanged) {
				// Another importer published since our GET. Fetch its successor
				// using the new bookmark rather than overwriting it with older data.
				continue
			}
			if err != nil {
				return res, err
			}
			res.Seen, res.Rows = count, count
		}
		res.Elapsed = time.Since(start).Round(time.Millisecond).String()
		return res, nil
	}
}

func storeMarketDownload(ctx context.Context, pool *pgxpool.Pool, path, dataset string, day time.Time, expected marketBookmark, download *marketDownload) (int64, error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Release()
	table, columns := "market_orders", marketOrderColumns
	fileTime := time.Now().UTC()
	if download.meta.LastModified != nil {
		fileTime = *download.meta.LastModified
	}
	if dataset == marketHistoryDataset {
		table, columns, fileTime = "market_region_history", marketExplorerHistoryColumns, day
	}
	staging := "everef_staging_" + table
	drop, err := pgbulk.Staging(ctx, conn, staging, table)
	if err != nil {
		return 0, err
	}
	defer drop()
	source := bzip2.NewReader(download.file)
	writer := pgbulk.NewCopier(ctx, conn, staging, columns)
	if dataset == marketHistoryDataset {
		err = parseMarketExplorerHistory(source, day.Format(dateLayout), writer)
	} else {
		err = parseMarketOrders(source, fileTime, writer)
	}
	if err != nil {
		return 0, err
	}
	if err := writer.Flush(); err != nil {
		return 0, err
	}
	if writer.Written() == 0 {
		return 0, fmt.Errorf("empty market snapshot %s; refusing to replace stored rows", path)
	}

	// Only the final replacement and its bookmark need a shared transaction.
	// Serialize writers for the same path, including the first import when
	// there is no bookmark row to lock. Other sources can publish independently.
	tx, err := conn.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", path); err != nil {
		return 0, err
	}
	current, err := readMarketBookmark(ctx, tx, path)
	if err != nil {
		return 0, err
	}
	if !expected.matches(current) {
		return 0, errMarketBookmarkChanged
	}
	if dataset == marketHistoryDataset {
		if _, err := tx.Exec(ctx, "DELETE FROM market_region_history WHERE date=$1", day); err != nil {
			return 0, err
		}
		_, err = tx.Exec(ctx, pgbulk.MergeSQL(table, staging, columns, []string{"type_id", "region_id", "date"}, pgbulk.DoUpdate))
	} else {
		if _, err := tx.Exec(ctx, "TRUNCATE market_orders"); err != nil {
			return 0, err
		}
		_, err = tx.Exec(ctx, `INSERT INTO market_orders (`+strings.Join(columns, ", ")+`)
			SELECT DISTINCT ON (order_id) `+strings.Join(columns, ", ")+` FROM `+staging+` ORDER BY order_id`)
	}
	if err != nil {
		return 0, fmt.Errorf("replace %s: %w", path, err)
	}
	if err := recordMarketSource(ctx, tx, path, dataset, download.meta, &fileTime, writer.Written()); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return writer.Written(), nil
}
