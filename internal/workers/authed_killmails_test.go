package workers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eve-kill/shrike/internal/esi"
	"github.com/eve-kill/shrike/internal/killmail"
	"github.com/eve-kill/shrike/internal/queue"
	"github.com/eve-kill/shrike/internal/sso"
	"github.com/redis/go-redis/v9"
	"github.com/riverqueue/river"
)

func TestAuthenticatedKillmailFetchWritesOperationalLog(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()

	const (
		characterID int32 = 2_140_001_000
		endpoint          = "/characters/2140001000/killmails/recent/"
	)

	if _, err := pool.Exec(ctx, `
        INSERT INTO users (
            character_id, character_name, character_owner_hash, session_id,
            created_at, updated_at
        ) VALUES (
            $1, 'Shrike Auth Fetch Test', 'shrike-auth-fetch-test',
            gen_random_uuid(), now(), now()
        )
        ON CONFLICT (character_id) DO NOTHING`, characterID); err != nil {
		t.Fatal(err)
	}
	_, _ = pool.Exec(ctx,
		`DELETE FROM esi_request_logs WHERE character_id = $1 AND endpoint = $2`,
		characterID, endpoint)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(),
			`DELETE FROM esi_request_logs WHERE character_id = $1 AND endpoint = $2`,
			characterID, endpoint)
		_, _ = pool.Exec(context.Background(),
			`DELETE FROM users WHERE character_id = $1`, characterID)
	})

	d := &Deps{Pool: pool}
	d.logKillmailFetch(ctx, characterID, endpoint, "character_killmail_fetch",
		killmailWalk{
			Status: 200,
			Refs: []esi.WarKillmailRef{
				{KillmailID: 900_000_001},
				{KillmailID: 900_000_002},
				{KillmailID: 900_000_003},
			},
		},
		[]killmail.Ref{
			{KillmailID: 900_000_001},
			{KillmailID: 900_000_003},
		},
		1250*time.Millisecond,
	)

	var (
		status      *int16
		success     bool
		items, new  int
		newIDsBody  []byte
		source      string
		durationMS  *int32
		errorDetail *string
	)
	err := pool.QueryRow(ctx, `
        SELECT status_code, success, items_returned, new_items,
               new_item_ids, source, request_duration_ms, error_message
        FROM esi_request_logs
        WHERE character_id = $1 AND endpoint = $2
        ORDER BY id DESC LIMIT 1`, characterID, endpoint).
		Scan(&status, &success, &items, &new, &newIDsBody, &source, &durationMS, &errorDetail)
	if err != nil {
		t.Fatal(err)
	}

	if status == nil || *status != 200 || !success {
		t.Errorf("status/success = %v/%v, want 200/true", status, success)
	}
	if items != 3 || new != 2 {
		t.Errorf("items/new = %d/%d, want 3/2", items, new)
	}
	if source != "character_killmail_fetch" {
		t.Errorf("source = %q", source)
	}
	if durationMS == nil || *durationMS != 1250 {
		t.Errorf("duration = %v ms, want 1250", durationMS)
	}
	if errorDetail != nil {
		t.Errorf("successful fetch recorded error %q", *errorDetail)
	}

	var newIDs []int64
	if err := json.Unmarshal(newIDsBody, &newIDs); err != nil {
		t.Fatal(err)
	}
	if len(newIDs) != 2 || newIDs[0] != 900_000_001 || newIDs[1] != 900_000_003 {
		t.Errorf("new_item_ids = %v", newIDs)
	}
}

func TestDelayedKillmailAcceptsIntegerHours(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	ref := killmail.Ref{
		KillmailID:   2_100_000_001,
		KillmailHash: "shrike-delay-interval-test",
	}
	_, _ = pool.Exec(ctx,
		`DELETE FROM esi_killmail_delayed WHERE killmail_id = $1`, ref.KillmailID)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(),
			`DELETE FROM esi_killmail_delayed WHERE killmail_id = $1`, ref.KillmailID)
	})

	if err := killmail.Delay(ctx, pool, ref, 3); err != nil {
		t.Fatalf("Delay with integer hours: %v", err)
	}

	var remainingSeconds int64
	if err := pool.QueryRow(ctx, `
        SELECT extract(epoch FROM delayed_until - now())::bigint
        FROM esi_killmail_delayed
		WHERE killmail_id = $1`, ref.KillmailID).Scan(&remainingSeconds); err != nil {
		t.Fatal(err)
	}
	if remainingSeconds < 3*60*60-60 || remainingSeconds > 3*60*60 {
		t.Errorf("remaining delay = %ds, want approximately 3h", remainingSeconds)
	}
}

type killmailTestTransport func(*http.Request) (*http.Response, error)

func (f killmailTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestAuthenticatedKillmailWaitsForRefreshedBearer(t *testing.T) {
	if os.Getenv("TEST_DATABASE_URL") == "" || os.Getenv("TEST_REDIS_ADDR") == "" {
		t.Skip("requires disposable PostgreSQL and Redis")
	}
	ctx := context.Background()
	pool := testPool(t)
	const characterID, corporationID, killID = 2140001001, 2140001002, 2140001003
	_, err := pool.Exec(ctx, `INSERT INTO users(character_id,character_name,character_owner_hash,session_id)
		VALUES($1,'Bearer fixture','fixture',gen_random_uuid())`, characterID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, err := pool.Exec(ctx, "DELETE FROM users WHERE character_id=$1", characterID)
		if err != nil {
			t.Error(err)
		}
		_, err = pool.Exec(ctx, "DELETE FROM esi_killmail_delayed WHERE killmail_id=$1", killID)
		if err != nil {
			t.Error(err)
		}
	})
	_, err = pool.Exec(ctx, `INSERT INTO user_esi_tokens(character_id,access_token,refresh_token,token_expiry,scopes,delay)
		VALUES($1,'expired','fixture',now()-interval '1 minute',$2,1)`, characterID, []string{sso.ScopeCharacterKillmails, sso.ScopeCorporationKillmails})
	if err != nil {
		t.Fatal(err)
	}
	// The production ESI client uses disposable Redis for its budgets; the
	// transport below handles every ESI call in-process.
	rdb := redis.NewClient(&redis.Options{Addr: os.Getenv("TEST_REDIS_ADDR"), DB: 11, MaxRetries: -1})
	t.Cleanup(func() { _ = rdb.Close() })
	client := esi.NewForTest("https://offline.invalid", "worker-test", rdb, rdb)
	deps := &Deps{Pool: pool, ESI: client}
	pilot := &CharacterKillmailWorker{Deps: deps}
	corp := &CorporationKillmailWorker{Deps: deps}
	corpJob := &river.Job[queue.CorporationKillmailArgs]{Args: queue.CorporationKillmailArgs{CharacterID: characterID, CorporationID: corporationID}}
	client.HTTP.Transport = killmailTestTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("sent a request with an expired bearer")
		return nil, nil
	})
	if err := pilot.Work(ctx, &river.Job[queue.CharacterKillmailArgs]{Args: queue.CharacterKillmailArgs{CharacterID: characterID}}); err != nil {
		t.Fatal(err)
	}
	if err := corp.Work(ctx, corpJob); err != nil {
		t.Fatal(err)
	}

	setBearer := func(bearer string) {
		t.Helper()
		if _, err := pool.Exec(ctx, "UPDATE user_esi_tokens SET access_token=$1,token_expiry=now()+interval '20 minutes' WHERE character_id=$2", bearer, characterID); err != nil {
			t.Fatal(err)
		}
	}
	response := func(code int, body string) *http.Response {
		return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
	}
	setBearer("rejected")
	calls := 0
	client.HTTP.Transport = killmailTestTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Header.Get("Authorization") != "Bearer rejected" {
			t.Fatal("unexpected bearer")
		}
		if req.URL.Query().Get("page") == "1" {
			res := response(200, `[{"killmail_id":2140001003,"killmail_hash":"test-hash"}]`)
			res.Header.Set("X-Pages", "2")
			return res, nil
		}
		return response(401, "{}"), nil
	})
	if _, ok := errors.AsType[*river.JobCancelError](corp.Work(ctx, corpJob)); !ok || calls != 2 {
		t.Fatalf("rejected bearer must finish its poll after 2 requests; calls=%d cancelled=%v", calls, ok)
	}
	var recorded, delayed bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM esi_request_logs WHERE character_id=$1 AND status_code=401 AND NOT success AND new_items=1),
		EXISTS(SELECT 1 FROM esi_killmail_delayed WHERE killmail_id=$2)`, characterID, killID).Scan(&recorded, &delayed); err != nil || !recorded || !delayed {
		t.Fatalf("partial page: ledger=%v delayed=%v err=%v", recorded, delayed, err)
	}

	client.HTTP.Transport = killmailTestTransport(func(req *http.Request) (*http.Response, error) {
		switch req.Header.Get("Authorization") {
		case "Bearer rejected":
			// A concurrent refresh stored its replacement while ESI was responding.
			setBearer("replacement")
			return response(401, "{}"), nil
		case "Bearer replacement":
			return response(200, "[]"), nil
		default:
			t.Fatal("unexpected bearer")
			return nil, nil
		}
	})
	if snooze, ok := errors.AsType[*river.JobSnoozeError](corp.Work(ctx, corpJob)); !ok || snooze.Duration != 0 {
		t.Fatalf("expected immediate handoff to replacement bearer; got %v", snooze)
	}
	if err := corp.Work(ctx, corpJob); err != nil {
		t.Fatal(err)
	}
	token, err := sso.LoadToken(ctx, pool, characterID)
	if err != nil || token == nil || token.Disabled || len(token.RevokedScopes) != 0 || token.CharacterFailureCount != 0 {
		t.Fatalf("401 changed grant state or failed to reload: %v", err)
	}
}
