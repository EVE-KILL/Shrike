package api

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/eve-kill/shrike/internal/battle"
	"github.com/jackc/pgx/v5"
	"golang.org/x/sync/errgroup"
)

// DetectedBattleSummary contains the filter-independent data for the summary
// page. A seed inside a saved battle redirects to the canonical report.
type DetectedBattleSummary struct {
	Detail     json.RawMessage
	Events     []battle.ReportLoss
	RedirectID int32 `json:"-"`
}

func (r *HomepageReader) KillmailBattleSummary(ctx context.Context, killmailID int64) (DetectedBattleSummary, error) {
	span, err := r.killmailBattleRange(ctx, killmailID)
	if err != nil || span.BattleID != 0 {
		return DetectedBattleSummary{RedirectID: span.BattleID}, err
	}
	core, err := r.detectedBattleCore(ctx, span, true)
	if err != nil {
		return DetectedBattleSummary{}, err
	}
	var report DetectedBattleSummary
	group, loadCtx := errgroup.WithContext(ctx)
	group.Go(func() (err error) {
		report.Detail, err = r.detectedBattleDetail(loadCtx, span, core)
		return
	})
	group.Go(func() (err error) {
		report.Events, err = r.detectedBattleLosses(loadCtx, core.window(span), core.lossKills)
		return
	})
	if err := group.Wait(); err != nil {
		return DetectedBattleSummary{}, err
	}
	return report, nil
}

// Retain the assignment and statistics shared by detected battle readers.
// The attacker list is only needed while producing these totals. A cold
// summary can pass its inclusive kills directly to the loss reader, but
// these request-local rows never enter the shared cache.
type detectedBattleCore struct {
	// Derived detail and losses belong to this version of the team stats.
	// A stale-while-revalidate refresh of the old version cannot overwrite them.
	Generation int64
	Assignment battle.TeamAssignment
	Stats      battleDetailStats
	lossKills  []battle.Killmail
}

func (r *HomepageReader) detectedBattleCore(ctx context.Context, span killmailBattleRange, includeLossWindow bool) (detectedBattleCore, error) {
	return cachedHomepage(ctx, r, "killmail-battle-core:"+span.cacheSuffix(), 30*time.Second, func(ctx context.Context) (detectedBattleCore, error) {
		window, kills, err := loadDetectedBattleWindow(ctx, r.db, span, includeLossWindow)
		if err != nil {
			return detectedBattleCore{}, err
		}
		return detectedBattleCore{
			Generation: time.Now().UnixNano(), Assignment: window.Assignment,
			Stats: summarizeBattleDetail(window), lossKills: kills,
		}, nil
	})
}

func (r *HomepageReader) detectedBattleDetail(ctx context.Context, span killmailBattleRange, core detectedBattleCore) (json.RawMessage, error) {
	key := fmt.Sprintf("killmail-battle-detail:%s:%d", span.cacheSuffix(), core.Generation)
	return cachedHomepage(ctx, r, key, 30*time.Second, func(ctx context.Context) (json.RawMessage, error) {
		detail, err := formatBattleDetail(ctx, r.db, core.window(span), core.Stats, nil)
		if err != nil {
			return nil, err
		}
		delete(detail, "killmail_id")
		return json.Marshal(normalizeJSON(detail))
	})
}

func (r *HomepageReader) detectedBattleLosses(ctx context.Context, window conflictBattleWindow, prefetched []battle.Killmail) ([]battle.ReportLoss, error) {
	key := fmt.Sprintf("battle-losses:%d:%d:%d:%d", window.SystemID, window.Start.UnixNano(), window.End.UnixNano(), window.detectedGeneration)
	return cachedHomepage(ctx, r, key, 30*time.Second, func(ctx context.Context) ([]battle.ReportLoss, error) {
		kills := prefetched
		if kills == nil {
			var err error
			kills, err = loadConflictBattleKillmails(ctx, r.db, window.SystemIDs, window.Start, window.End, false)
			if err != nil {
				return nil, err
			}
		}
		return labelDetectedBattleLosses(ctx, r.db, kills)
	})
}

func labelDetectedBattleLosses(ctx context.Context, db Database, kills []battle.Killmail) ([]battle.ReportLoss, error) {
	if db == nil {
		return nil, fmt.Errorf("API database is not configured")
	}
	// Many pilots fly the same hull. Resolve each distinct label once, so a
	// large loss window does not repeat the ship and group joins per kill.
	types := make(map[int32]struct{})
	for _, k := range kills {
		if k.VictimShipTypeID != 0 {
			types[k.VictimShipTypeID] = struct{}{}
		}
	}
	type shipLabel struct {
		name, groupName string
		groupID         int64
	}
	labels := make(map[int32]shipLabel, len(types))
	rows, err := db.Query(ctx, `
		SELECT ship.type_id, COALESCE(ship.name, ''), COALESCE(ship.group_id, 0), COALESCE(g.name, '')
		FROM inv_types ship LEFT JOIN inv_groups g ON g.group_id = ship.group_id
		WHERE ship.type_id = ANY($1::int[])`, conflictSetIDs(types))
	if err != nil {
		return nil, err
	}
	var id int32
	var label shipLabel
	if _, err := pgx.ForEachRow(rows, []any{&id, &label.name, &label.groupID, &label.groupName}, func() error {
		labels[id] = label
		return nil
	}); err != nil {
		return nil, err
	}
	losses := make([]battle.ReportLoss, len(kills))
	for i, k := range kills {
		l := labels[k.VictimShipTypeID]
		losses[i] = battle.ReportLoss{
			ID: k.KillmailID, Time: k.KillmailTime.Format(time.RFC3339Nano),
			CorpID: int64(k.VictimCorporationID), AllianceID: int64(k.VictimAllianceID),
			ShipID: int64(k.VictimShipTypeID), ShipName: l.name, GroupID: l.groupID, GroupName: l.groupName,
			Value: k.TotalValue,
		}
	}
	return losses, nil
}
