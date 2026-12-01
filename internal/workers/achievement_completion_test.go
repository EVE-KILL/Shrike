package workers

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eve-kill/shrike/internal/queue"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"
)

type interruptedAchievementWorker struct{ *AchievementsWorker }

func (w *interruptedAchievementWorker) NextRetry(*river.Job[queue.AchievementsArgs]) time.Time {
	return time.Now().Add(time.Hour)
}

func (w *interruptedAchievementWorker) Work(ctx context.Context, job *river.Job[queue.AchievementsArgs]) error {
	if job.Attempt == 1 {
		// The worker already decoded its input. Make JobCompleteTx fail when
		// it decodes the row returned by its UPDATE, after writing the awards.
		if _, err := w.Deps.Pool.Exec(ctx, `UPDATE river_job SET args = '{"killmail_id":"invalid"}' WHERE id = $1`, job.ID); err != nil {
			return err
		}
		return w.AchievementsWorker.Work(ctx, job)
	}
	if err := w.AchievementsWorker.Work(ctx, job); err != nil {
		return err
	}
	// A stale execution arriving after commit must not award again. Even an
	// error on return must leave River's committed completion authoritative.
	if err := w.AchievementsWorker.Work(ctx, job); err != nil {
		return err
	}
	return errors.New("interrupted after commit")
}

func TestAchievementJobCompletionIsAtomic(t *testing.T) {
	if os.Getenv("TEST_DATABASE_URL") == "" {
		t.Skip("set TEST_DATABASE_URL to run a River client against a test database")
	}
	pool := testPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	const queueName = "shrike_test_achievement_completion"
	workers := river.NewWorkers()
	river.AddWorker(workers, &interruptedAchievementWorker{&AchievementsWorker{Deps: &Deps{Pool: pool}}})
	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Workers: workers, Queues: map[string]river.QueueConfig{queueName: {MaxWorkers: 1}},
		TestOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	// A negative character ID keeps the fixture outside EVE's ID range.
	const characterID = -1999999001
	if _, err := pool.Exec(ctx, `INSERT INTO characters (character_id, name) VALUES ($1, 'Atomic award test')`, int32(characterID)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM entity_achievements WHERE entity_id = $1`, int32(characterID))
		_, _ = pool.Exec(context.Background(), `DELETE FROM characters WHERE character_id = $1`, int32(characterID))
	})

	events, unsubscribe := client.Subscribe(river.EventKindJobCompleted, river.EventKindJobFailed)
	defer unsubscribe()
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stop, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		if err := client.Stop(stop); err != nil {
			t.Error(err)
		}
	}()
	args := queue.AchievementsArgs{KillmailID: -1001, PayloadVersion: 2, Attackers: []queue.AchievementAttacker{{CharacterID: characterID}}}
	inserted, err := client.Insert(ctx, args, &river.InsertOpts{Queue: queueName, MaxAttempts: 2})
	if err != nil {
		t.Fatal(err)
	}
	id := inserted.Job.ID
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM river_job WHERE id = $1`, id) })
	wait := func(want rivertype.JobState) *rivertype.JobRow {
		t.Helper()
		select {
		case event := <-events:
			if event.Job.ID != id || event.Job.State != want {
				t.Fatalf("unexpected River event: %+v", event)
			}
			return event.Job
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return nil
		}
	}
	assertTotals := func(wantCount, wantPoints int) {
		t.Helper()
		var count, points int
		if err := pool.QueryRow(ctx, `SELECT
			(SELECT coalesce(sum(current_count), 0) FROM entity_achievements WHERE entity_id = $1),
			coalesce(achievement_points, 0) FROM characters WHERE character_id = $1`, int32(characterID)).Scan(&count, &points); err != nil {
			t.Fatal(err)
		}
		if count != wantCount || points != wantPoints {
			t.Fatalf("count/points = %d/%d, want %d/%d", count, points, wantCount, wantPoints)
		}
	}
	failed := wait(rivertype.JobStateRetryable)
	if len(failed.Errors) != 1 || !strings.Contains(failed.Errors[0].Error, "cannot unmarshal string") {
		t.Fatalf("expected completion decode error, got %+v", failed.Errors)
	}
	assertTotals(0, 0)
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE river_job SET args = $1 WHERE id = $2`, inserted.Job.EncodedArgs, id); err != nil {
			return err
		}
		_, err := client.JobRetryTx(ctx, tx, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	wait(rivertype.JobStateCompleted)
	assertTotals(1, 10)
}
