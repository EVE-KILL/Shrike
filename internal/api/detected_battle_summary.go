package api

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/eve-kill/shrike/internal/battle"
	"github.com/jackc/pgx/v5"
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
	// Check the seed on every request before consulting the shared summary:
	// a newly saved battle takes precedence over an earlier detected fight.
	return cachedHomepage(ctx, r, "killmail-battle-summary:"+span.cacheSuffix(), 30*time.Second, func(ctx context.Context) (DetectedBattleSummary, error) {
		if r.db == nil {
			return DetectedBattleSummary{}, fmt.Errorf("API database is not configured")
		}
		window, losses, err := loadDetectedBattleWindow(ctx, r.db, span, true)
		if err != nil {
			return DetectedBattleSummary{}, err
		}
		detail, err := buildBattleDetail(ctx, Options{DB: r.db}, window, nil, false)
		if err != nil {
			return DetectedBattleSummary{}, err
		}
		// Different seed IDs and filters share this document. Only the public
		// per-killmail API includes the seed ID in its detail response.
		delete(detail, "killmail_id")
		raw, err := json.Marshal(normalizeJSON(detail))
		return DetectedBattleSummary{Detail: raw, Events: losses}, err
	})
}

// Team assignment uses only the detected kills. The loss explorer includes
// both ends of the full time window, even when a boundary kill wasn't part of
// the detection input. Read the superset once and preserve both definitions.
func loadDetectedBattleKillsAndLosses(ctx context.Context, db Database, span killmailBattleRange) ([]battle.Killmail, []battle.ReportLoss, error) {
	kills, err := loadConflictBattleKillmails(ctx, db, []int32{span.SystemID}, span.Start, span.End, false)
	if err != nil {
		return nil, nil, err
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
		return nil, nil, err
	}
	var id int32
	var label shipLabel
	if _, err := pgx.ForEachRow(rows, []any{&id, &label.name, &label.groupID, &label.groupName}, func() error {
		labels[id] = label
		return nil
	}); err != nil {
		return nil, nil, err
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
	first := sort.Search(len(kills), func(i int) bool { return !kills[i].KillmailTime.Before(span.FirstKill) })
	end := sort.Search(len(kills), func(i int) bool { return kills[i].KillmailTime.After(span.LastKill) })
	return kills[first:end], losses, nil
}
