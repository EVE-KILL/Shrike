package api

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Rank the same 500 pilots as the public warzone activity table before looking
// up their current corporations. Each attacker counts once per killmail.
const entityFactionMilitiaSQL = `
WITH recent AS MATERIALIZED (
    SELECT killmail_id, victim_character_id, victim_faction_id
    FROM killmails
    WHERE victim_faction_id IN ($1, $2) AND killmail_time >= $3
), activity AS (
    SELECT a.character_id, COUNT(*) AS events
    FROM recent k
    CROSS JOIN LATERAL (
        SELECT DISTINCT character_id FROM killmail_attackers
        WHERE killmail_id = k.killmail_id AND character_id IS NOT NULL AND faction_id = $1
    ) a
    GROUP BY a.character_id
    UNION ALL
    SELECT victim_character_id, COUNT(*)
    FROM recent
    WHERE victim_faction_id = $1 AND victim_character_id IS NOT NULL
    GROUP BY victim_character_id
), pilots AS (
    SELECT character_id FROM activity
    GROUP BY character_id ORDER BY SUM(events) DESC, character_id LIMIT 500
)
SELECT ch.corporation_id, COALESCE(co.name, '') AS corp_name, COUNT(*)::int AS pilots
FROM pilots p
JOIN characters ch USING (character_id)
LEFT JOIN corporations co ON co.corporation_id = ch.corporation_id
WHERE ch.corporation_id IS NOT NULL AND ch.corporation_id <> 0
GROUP BY ch.corporation_id, co.name
ORDER BY pilots DESC, ch.corporation_id LIMIT 10`

func (r *HomepageReader) EntityFactionMilitiaCorps(ctx context.Context, id int64) ([]EntityFactionMilitiaCorp, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("faction database is not configured")
	}
	var opponent int32
	for _, matchup := range factionWarMatchups {
		if int64(matchup.Side1.ID) == id {
			opponent = matchup.Side2.ID
			break
		}
		if int64(matchup.Side2.ID) == id {
			opponent = matchup.Side1.ID
			break
		}
	}
	if opponent == 0 {
		return nil, fmt.Errorf("faction has no warzone")
	}
	key := fmt.Sprintf("faction-militia-corps:%d", id)
	return cachedHomepage(ctx, r, key, 10*time.Minute, func(ctx context.Context) ([]EntityFactionMilitiaCorp, error) {
		rows, err := r.db.Query(ctx, entityFactionMilitiaSQL, id, opponent, time.Now().UTC().Add(-30*24*time.Hour))
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, pgx.RowToStructByPos[EntityFactionMilitiaCorp])
	})
}
