package api

import "context"

// Entity cards need the five leading organizations, team totals and the
// untruncated organization count. The public list includes additional
// member-level statistics; keep its tie and independent-corporation rules.
const entityBattleCardTeamsSQL = `
	WITH members AS MATERIALIZED (
		SELECT t.battle_id, t.team_index, t.total_kills, t.total_isk_destroyed,
		       m.id, m.corporation_id, m.alliance_id, m.kills, m.isk_destroyed
		FROM battle_teams t
		LEFT JOIN battle_team_members m ON m.battle_team_id = t.id
		WHERE t.battle_id = ANY($1::int[])
	), teams AS (
		SELECT DISTINCT ON (battle_id, team_index)
		       battle_id, team_index, total_kills, total_isk_destroyed
		FROM members ORDER BY battle_id, team_index, id
	), organizations AS (
		SELECT battle_id, team_index, COALESCE(alliance_id, 0) AS alliance_id,
		       (array_agg(corporation_id ORDER BY id))[1] AS corporation_id,
		       (array_agg(alliance_id ORDER BY id))[1] AS first_alliance_id,
		       sum(COALESCE(kills, 0))::double precision
		         + sum(COALESCE(isk_destroyed, 0) ORDER BY id) AS score
		FROM members WHERE corporation_id <> 0
		GROUP BY battle_id, team_index, COALESCE(alliance_id, 0)
	), scored AS (
		SELECT o.*, count(*) OVER team AS alliance_count,
		       rank() OVER (team ORDER BY score DESC) AS position
		FROM organizations o WINDOW team AS (PARTITION BY battle_id, team_index)
	), ranked AS (
		-- Score ties at the cutoff must reach the name tie-breakers. The
		-- public Go ranking compares strings by bytes and formats nil as <nil>.
		SELECT s.*, a.name AS alliance_name, c.name AS corporation_name,
		       row_number() OVER (PARTITION BY s.battle_id, s.team_index ORDER BY
		         score DESC, COALESCE(a.name, '<nil>') COLLATE "C",
		         COALESCE(c.name, '<nil>') COLLATE "C",
		         COALESCE(NULLIF(s.alliance_id, 0)::text, '<nil>') COLLATE "C",
		         s.corporation_id::text COLLATE "C") AS rank
		FROM scored s
		LEFT JOIN alliances a ON a.alliance_id = s.first_alliance_id
		LEFT JOIN corporations c ON c.corporation_id = s.corporation_id
		WHERE s.position <= 5
	)
	SELECT t.battle_id, t.team_index, COALESCE(t.total_kills, 0),
	       COALESCE(t.total_isk_destroyed, 0), COALESCE(r.alliance_count, 0),
	       COALESCE(r.alliance_id, 0), COALESCE(r.alliance_name, ''),
	       CASE WHEN r.alliance_id = 0 THEN r.corporation_id ELSE 0 END,
	       CASE WHEN r.alliance_id = 0 THEN COALESCE(r.corporation_name, '') ELSE '' END
	FROM teams t LEFT JOIN ranked r
	  ON r.battle_id = t.battle_id AND r.team_index = t.team_index AND r.rank <= 5
	ORDER BY t.battle_id, t.team_index, r.rank`

func attachEntityBattleCardTeams(ctx context.Context, db Database, cards []EntityBattleEntry) error {
	if len(cards) == 0 {
		return nil
	}
	ids := make([]int32, len(cards))
	byID := make(map[int64]*EntityBattleEntry, len(cards))
	for i := range cards {
		card := &cards[i]
		card.Teams = []EntityBattleTeam{}
		ids[i] = int32(card.BattleID) // battles.battle_id is int4.
		byID[card.BattleID] = card
	}
	rows, err := db.Query(ctx, entityBattleCardTeamsSQL, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	var previousBattle, previousIndex int64
	var team *EntityBattleTeam
	for rows.Next() {
		var id, index int64
		var totals EntityBattleTeam
		var org EntityBattleOrganization
		err := rows.Scan(&id, &index, &totals.TotalKills, &totals.TotalISKDestroyed, &totals.AllianceCount,
			&org.AllianceID, &org.AllianceName, &org.CorporationID, &org.CorporationName)
		if err != nil {
			return err
		}
		if team == nil || id != previousBattle || index != previousIndex {
			card := byID[id]
			totals.TopAlliances = make([]EntityBattleOrganization, 0, min(5, totals.AllianceCount))
			card.Teams = append(card.Teams, totals)
			team = &card.Teams[len(card.Teams)-1]
			previousBattle, previousIndex = id, index
		}
		if totals.AllianceCount > 0 {
			team.TopAlliances = append(team.TopAlliances, org)
		}
	}
	return rows.Err()
}
