package api

import (
	"context"
	"math"
	"strconv"
	"time"
)

const (
	dimDiesToCorporation = 21
	dimDiesToAlliance    = 22
	dimKilledCorporation = 31
	dimKilledAlliance    = 32
)

func loadEntityPageStats(
	ctx context.Context,
	opts Options,
	kind string,
	id int64,
	req *legacyRequest,
) (any, error) {
	entityType, ok := entityPageStatsType(kind)
	if !ok {
		return nil, apiError(400, "Invalid entity type")
	}
	days := entityPageQueryInt(req.Query.Get("days"), 0)
	window := entityPageDaysWindow(days)
	return loadEntityDashboardStats(ctx, opts.DB, kind, entityType, id, days, window)
}

func entityPageStatsType(kind string) (int, bool) {
	switch kind {
	case entityPageCharacter:
		return entityCharacter, true
	case entityPageCorporation:
		return entityCorporation, true
	case entityPageAlliance:
		return entityAlliance, true
	default:
		return 0, false
	}
}

func entityPageQueryInt(raw string, fallback int) int {
	if stringsTrimmed := stringTrimSpace(raw); stringsTrimmed != "" {
		value, err := strconv.ParseFloat(stringsTrimmed, 64)
		if err == nil && !math.IsNaN(value) && !math.IsInf(value, 0) {
			if value > float64(math.MaxInt) {
				return math.MaxInt
			}
			if value < float64(math.MinInt) {
				return math.MinInt
			}
			return int(value)
		}
	}
	return fallback
}

func stringTrimSpace(value string) string {
	start, end := 0, len(value)
	for start < end {
		switch value[start] {
		case ' ', '\t', '\r', '\n':
			start++
		default:
			goto trailing
		}
	}
trailing:
	for end > start {
		switch value[end-1] {
		case ' ', '\t', '\r', '\n':
			end--
		default:
			return value[start:end]
		}
	}
	return value[start:end]
}

func entityPageDaysWindow(days int) string {
	switch {
	case days <= 0:
		return "alltime"
	case days <= 1:
		return "1d"
	case days <= 7:
		return "7d"
	case days <= 14:
		return "14d"
	case days <= 30:
		return "30d"
	case days <= 90:
		return "90d"
	case days <= 180:
		return "180d"
	default:
		return "365d"
	}
}

func loadEntityDashboardStats(
	ctx context.Context,
	db Database,
	kind string,
	entityType int,
	id int64,
	days int,
	window string,
) (map[string]any, error) {
	return readEntityDashboardStats(ctx, db, kind, entityType, id, days, window, false)
}

// The API includes ships for all entity types and weekday matrices for pilots.
// The Go character page displays hourly kills and affiliation rankings.
func readEntityDashboardStats(ctx context.Context, db Database, kind string, entityType int, id int64, days int, window string, forPage bool) (map[string]any, error) {
	periodType, fromDate := statsWindow(window)
	statsSQL := `
		SELECT
			COALESCE(SUM(kills), 0)::bigint AS kills,
			COALESCE(SUM(losses), 0)::bigint AS losses,
			COALESCE(SUM(solo_kills), 0)::bigint AS solo_kills,
			COALESCE(SUM(npc_losses), 0)::bigint AS npc_losses,
			COALESCE(SUM(final_blows), 0)::bigint AS final_blows,
			COALESCE(SUM(points), 0)::bigint AS points,
			COALESCE(SUM(isk_destroyed), 0)::double precision AS isk_destroyed,
			COALESCE(SUM(isk_lost), 0)::double precision AS isk_lost`
	if kind == entityPageCharacter {
		statsSQL += `,
			COALESCE(SUM(solo_losses), 0)::bigint AS solo_losses,
			COALESCE(SUM(sum_attacker_count), 0)::bigint AS sum_attacker_count`
		if !forPage {
			statsSQL += `,
				COALESCE(SUM(damage_dealt), 0)::bigint AS damage_dealt,
				COALESCE(SUM(damage_taken), 0)::bigint AS damage_taken`
		}
	}
	statsSQL += ` FROM stats WHERE entity_type = $1 AND entity_id = $2 AND period_type = $3`
	statsArgs := []any{entityType, id, periodType}
	if fromDate != "" {
		statsSQL += ` AND period_start >= $4::date`
		statsArgs = append(statsArgs, fromDate)
	}
	queries := []databaseQuery{{SQL: statsSQL, Args: statsArgs}}
	categories := []int16{dimShipFlown, dimShipLost, dimDiesToCorporation, dimDiesToAlliance}
	if forPage && kind == entityPageCharacter {
		categories = categories[2:]
	}
	for _, category := range categories {
		queries = append(queries, dashboardBreakdown(entityType, id, periodType, fromDate, category, !forPage))
	}
	breakdownResultEnd := len(queries)
	characterResultStart := breakdownResultEnd
	if kind == entityPageCharacter {
		since := time.Date(2003, time.January, 1, 0, 0, 0, 0, time.UTC)
		if days > 0 {
			// Bound arithmetic to time.Duration's useful range. The stats
			// window is already snapped to 365d, while this raw-table detail
			// only exists for the activity visualization.
			rawDays := min(days, 100000)
			since = time.Now().UTC().AddDate(0, 0, -rawDays)
		}
		activitySQL := dashboardActivitySQL
		if forPage {
			activitySQL = `SELECT EXTRACT(HOUR FROM killmail_time)::int AS hour, count(*)::bigint AS kills
				FROM killmail_attackers WHERE character_id = $1 AND killmail_time >= $2 GROUP BY hour`
		}
		queries = append(queries,
			databaseQuery{
				SQL:  activitySQL,
				Args: []any{id, since},
			},
			databaseQuery{
				SQL:  characterFleetAffiliationsSQL,
				Args: []any{id, since},
			},
		)
	}

	results, err := queryMapsConcurrent(ctx, db, queries...)
	if err != nil {
		return nil, err
	}
	stats := firstOrEmpty(results[0])
	rankings := map[int16][]map[string]any{
		dimShipFlown: {}, dimShipLost: {}, dimDiesToCorporation: {}, dimDiesToAlliance: {},
	}
	for i, rows := range results[1:breakdownResultEnd] {
		if len(rows) > 0 {
			rankings[categories[i]] = rows
		}
	}

	kills := int64OrZero(stats["kills"])
	losses := int64OrZero(stats["losses"])
	iskDestroyed := float64OrZero(stats["isk_destroyed"])
	iskLost := float64OrZero(stats["isk_lost"])
	statsOut := map[string]any{
		"kills": kills, "losses": losses,
		"solo_kills":    int64OrZero(stats["solo_kills"]),
		"npc_losses":    int64OrZero(stats["npc_losses"]),
		"isk_destroyed": iskDestroyed, "isk_lost": iskLost,
		"points":         int64OrZero(stats["points"]),
		"final_blows":    int64OrZero(stats["final_blows"]),
		"efficiency":     efficiency(kills, losses),
		"isk_efficiency": iskEfficiency(iskDestroyed, iskLost),
	}
	out := map[string]any{
		"stats":              statsOut,
		"topShipsUsed":       rankings[dimShipFlown],
		"topShipsLost":       rankings[dimShipLost],
		"diesToCorporations": rankings[dimDiesToCorporation],
		"diesToAlliances":    rankings[dimDiesToAlliance],
	}
	if kind != entityPageCharacter {
		return out, nil
	}

	statsOut["solo_losses"] = int64OrZero(stats["solo_losses"])
	if !forPage {
		statsOut["damage_dealt"] = int64OrZero(stats["damage_dealt"])
		statsOut["damage_taken"] = int64OrZero(stats["damage_taken"])
	}
	if kills > 0 {
		blob := float64(int64OrZero(stats["sum_attacker_count"])) / float64(kills)
		statsOut["blob_factor"] = math.Round(blob*100) / 100
	} else {
		statsOut["blob_factor"] = float64(0)
	}

	heatMap := make(map[int]int64, 24)
	var killsMatrix, lossesMatrix [][]int64
	if !forPage {
		killsMatrix, lossesMatrix = make([][]int64, 7), make([][]int64, 7)
		for day := range 7 {
			killsMatrix[day] = make([]int64, 24)
			lossesMatrix[day] = make([]int64, 24)
		}
	}
	for hour := range 24 {
		heatMap[hour] = 0
	}
	for _, row := range results[characterResultStart] {
		hour := int(int64OrZero(row["hour"]))
		day := int(int64OrZero(row["dow"]))
		if hour < 0 || hour >= 24 || day < 0 || day >= 7 {
			continue
		}
		killsAt := int64OrZero(row["kills"])
		heatMap[hour] += killsAt
		if !forPage {
			killsMatrix[day][hour] = killsAt
			lossesMatrix[day][hour] = int64OrZero(row["losses"])
		}
	}
	peakHour, peakCount := 0, int64(0)
	for hour := range 24 {
		if heatMap[hour] > peakCount {
			peakHour, peakCount = hour, heatMap[hour]
		}
	}
	switch {
	case peakHour >= 7 && peakHour <= 11:
		statsOut["active_timezone"] = "AUTZ"
	case peakHour >= 12 && peakHour <= 21:
		statsOut["active_timezone"] = "EUTZ"
	default:
		statsOut["active_timezone"] = "USTZ"
	}

	flownWithCorps := []map[string]any{}
	flownWithAlliances := []map[string]any{}
	for _, row := range results[characterResultStart+1] {
		item := map[string]any{
			"id": row["id"], "name": row["name"], "count": row["count"],
		}
		if int64OrZero(row["target_type"]) == 0 {
			flownWithCorps = append(flownWithCorps, item)
		} else {
			flownWithAlliances = append(flownWithAlliances, item)
		}
	}
	out["heatMap"] = heatMap
	if !forPage {
		out["activity"] = map[string]any{"kills": killsMatrix, "losses": lossesMatrix}
	}
	out["fliesWithCorporations"] = flownWithCorps
	out["fliesWithAlliances"] = flownWithAlliances
	return out, nil
}

// Each ranking reads its own index range in parallel. Select only the
// measures and name table needed by that ranking, joining after LIMIT.
func dashboardBreakdown(entityType int, id int64, periodType int, fromDate string, category int16, includeISK bool) databaseQuery {
	measure, names, nameID := "losses", "inv_types", "type_id"
	switch category {
	case dimShipFlown:
		measure = "kills"
	case dimDiesToCorporation:
		names, nameID = "corporations", "corporation_id"
	case dimDiesToAlliance:
		names, nameID = "alliances", "alliance_id"
	}
	columns := "dim_id, COALESCE(SUM(" + measure + "), 0)::bigint AS count"
	fields := "top.dim_id AS ship_type_id, top.count, COALESCE(n.name, 'Unknown') AS ship_name"
	if category == dimDiesToCorporation || category == dimDiesToAlliance {
		fields = "top.dim_id AS id, top.count, COALESCE(n.name, 'Unknown') AS name"
		if includeISK {
			columns += ", COALESCE(SUM(isk_lost), 0)::double precision AS isk_lost"
			fields += ", top.isk_lost AS isk_value"
		}
	}
	query := databaseQuery{Args: []any{entityType, id, periodType, category}}
	where := "entity_type = $1 AND entity_id = $2 AND period_type = $3 AND dim_category = $4"
	if fromDate != "" {
		where += " AND period_start >= $5::date"
		query.Args = append(query.Args, fromDate)
	}
	query.SQL = `SELECT ` + fields + `
		FROM (SELECT ` + columns + ` FROM stats_breakdowns
		      WHERE ` + where + `
		      GROUP BY dim_id ORDER BY count DESC, dim_id LIMIT 10) top
		LEFT JOIN ` + names + ` n ON n.` + nameID + ` = top.dim_id
		ORDER BY top.count DESC, top.dim_id`
	return query
}

const dashboardActivitySQL = `
	WITH activity AS (
		SELECT EXTRACT(HOUR FROM a.killmail_time)::int AS hour,
		       EXTRACT(DOW FROM a.killmail_time)::int AS dow,
		       COUNT(*)::bigint AS kills, 0::bigint AS losses
		FROM killmail_attackers a
		WHERE a.character_id = $1
		  AND a.killmail_time >= $2
		GROUP BY hour, dow
		UNION ALL
		SELECT EXTRACT(HOUR FROM k.killmail_time)::int AS hour,
		       EXTRACT(DOW FROM k.killmail_time)::int AS dow,
		       0::bigint AS kills, COUNT(*)::bigint AS losses
		FROM killmails k
		WHERE k.victim_character_id = $1
		  AND k.killmail_time >= $2
		GROUP BY hour, dow
	)
	SELECT hour, dow, SUM(kills)::bigint AS kills,
	       SUM(losses)::bigint AS losses
	FROM activity
	GROUP BY hour, dow
	ORDER BY dow, hour`

// Fetch the pilot's projections in one index scan. A missing projection falls
// back to the original attackers, including on partially backfilled archives.
const characterFleetAffiliationsSQL = `
	WITH mine AS MATERIALIZED (
		SELECT DISTINCT killmail_id
		FROM killmail_attackers
		WHERE character_id = $1 AND killmail_time >= $2
	), prepared AS MATERIALIZED (
		SELECT killmail_id, kinds, entity_ids, sole_character_ids
		FROM killmail_fleet_affiliations
		WHERE killmail_id = ANY(ARRAY(SELECT killmail_id FROM mine))
	), summaries AS MATERIALIZED (
		SELECT m.killmail_id, f.kinds, f.entity_ids, f.sole_character_ids
		FROM mine m LEFT JOIN prepared f USING (killmail_id)
	), affiliations AS (
		SELECT f.kind, f.entity_id
		FROM summaries s
		CROSS JOIN LATERAL unnest(s.kinds, s.entity_ids, s.sole_character_ids) f(kind, entity_id, sole_character_id)
		WHERE f.sole_character_id IS DISTINCT FROM $1
		UNION ALL
		SELECT f.kind, f.entity_id
		FROM summaries s
		CROSS JOIN LATERAL (
			SELECT DISTINCT f.kind, f.entity_id
			FROM killmail_attackers a
			CROSS JOIN LATERAL (VALUES (0::smallint, a.corporation_id), (1::smallint, a.alliance_id)) f(kind, entity_id)
			WHERE a.killmail_id = s.killmail_id AND a.character_id <> $1 AND f.entity_id IS NOT NULL
		) f
		WHERE s.kinds IS NULL
	), ranked AS (
		SELECT kind, entity_id, count(*) AS count,
		       row_number() OVER (PARTITION BY kind ORDER BY count(*) DESC, entity_id) AS rank
		FROM affiliations
		GROUP BY kind, entity_id
	)
	SELECT r.kind::integer AS target_type, r.entity_id::bigint AS id, r.count,
	       CASE WHEN r.kind = 0 THEN COALESCE(c.name, 'Unknown') ELSE COALESCE(a.name, 'Unknown') END AS name
	FROM ranked r
	LEFT JOIN corporations c ON r.kind = 0 AND c.corporation_id = r.entity_id
	LEFT JOIN alliances a ON r.kind = 1 AND a.alliance_id = r.entity_id
	WHERE r.rank <= 10
	ORDER BY r.kind, r.rank`
