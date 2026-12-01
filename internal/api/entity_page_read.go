package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2/adapters/humago"
	"github.com/jackc/pgx/v5"
)

// EntityDetail gives Go-rendered pages the same consolidated data as the
// public /api/{character,corporation,alliance,faction}/{id} routes. A missing
// entity returns nil, matching the frontend's 404 handling.
func (r *HomepageReader) EntityDetail(ctx context.Context, kind string, id int64) (map[string]any, error) {
	return r.entityDetail(ctx, kind, id, entityFullDetail)
}

// EntityProfile loads the header shared across tabs. Only the history tab needs
// employment records and stint totals. Top ships belong to the public detail API.
func (r *HomepageReader) EntityProfile(ctx context.Context, kind string, id int64, history bool) (map[string]any, error) {
	header, err := r.entityDetail(ctx, kind, id, entityProfileOnly)
	if err != nil || header == nil || !history || (kind != entityPageCharacter && kind != entityPageCorporation) {
		return header, err
	}
	query, field := corporationHistorySQL, "allianceHistory"
	if kind == entityPageCharacter {
		query, field = characterHistorySQL, "corporationHistory"
	}
	key := fmt.Sprintf("entity-history:%s:%d", kind, id)
	rows, err := cachedHomepage(ctx, r, key, 2*time.Minute, func(ctx context.Context) ([]map[string]any, error) {
		return queryMaps(ctx, r.db, query, id)
	})
	if err != nil {
		return nil, err
	}
	detail := maps.Clone(header)
	detail[field] = nonNilEntityPageRows(rows)
	if kind == entityPageCharacter {
		detail["corporationHistoryQueued"] = len(rows) == 0
	}
	return detail, nil
}

func (r *HomepageReader) entityDetail(ctx context.Context, kind string, id int64, projection entityDetailProjection) (map[string]any, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("entity database is not configured")
	}
	if (kind != entityPageCharacter && kind != entityPageCorporation &&
		kind != entityPageAlliance && kind != entityPageFaction) || id < 1 || id > 2_147_483_647 {
		return nil, fmt.Errorf("invalid entity page identity")
	}
	if kind == entityPageAlliance || kind == entityPageFaction {
		projection = entityFullDetail
	}
	key := fmt.Sprintf("entity-detail:v2:%s:%d:%d", kind, id, projection)
	return cachedHomepage(ctx, r, key, 2*time.Minute, func(ctx context.Context) (map[string]any, error) {
		value, err := loadEntityDetail(ctx, r.db, kind, id, projection)
		if err != nil {
			var apiErr *legacyAPIError
			if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
				return nil, nil
			}
			return nil, err
		}
		result, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("invalid entity detail result")
		}
		return result, nil
	})
}

// EntityKilllist reuses the scoped killmail query and enrichment behind the
// public entity endpoint, including its numbered-page and cursor behavior.
func (r *HomepageReader) EntityKilllist(ctx context.Context, kind string, id int64, role string, page, limit int, after *int64, shipGroup int64) (KilllistPage, error) {
	if r == nil || r.db == nil {
		return KilllistPage{}, fmt.Errorf("entity database is not configured")
	}
	if (kind != entityPageCharacter && kind != entityPageCorporation && kind != entityPageAlliance && kind != entityPageFaction) ||
		(role != "combined" && role != "kills" && role != "losses") || id < 1 || id > 2_147_483_647 ||
		page < 1 || page > 1_000_000 || limit < 10 || limit > 100 || shipGroup < 0 || shipGroup > 2_147_483_647 {
		return KilllistPage{}, fmt.Errorf("invalid entity killlist options")
	}
	if after != nil && *after < 1 {
		return KilllistPage{}, fmt.Errorf("invalid entity killlist cursor")
	}
	var cursor int64
	if after != nil {
		cursor = *after
	}
	key := fmt.Sprintf("entity-killlist:%s:%d:%s:%d:%d:%d:%d", kind, id, role, page, limit, cursor, shipGroup)
	return cachedHomepage(ctx, r, key, time.Minute, func(ctx context.Context) (KilllistPage, error) {
		// The first page uses the cursor order, matching the public endpoint
		// without a page parameter. Subsequent numbered pages order by time.
		numberedPage := page
		if page == 1 {
			numberedPage = 0
		}
		result, err := readEntityKilllist(ctx, r.db, entityKilllistConfigs[kind], id, role, limit, cursor, numberedPage, shipGroup, false)
		if err != nil {
			return KilllistPage{}, err
		}
		kills := make([]KilllistRow, len(result.rows))
		for i, row := range result.rows {
			kills[i] = entityKilllistRow(row)
		}
		return KilllistPage{Kills: kills, HasMore: result.hasMore, Cursor: result.cursor, TotalPages: result.totalPages}, nil
	})
}

func entityKilllistRow(row map[string]any) KilllistRow {
	killTime, _ := row["killmail_time"].(time.Time)
	result := KilllistRow{
		KillmailID:               int64OrZero(row["killmail_id"]),
		KillmailTime:             killTime,
		TotalValue:               float64OrZero(row["total_value"]),
		AttackerCount:            int(int64OrZero(row["attacker_count"])),
		IsNPC:                    boolValueOrFalse(row["is_npc"]),
		IsSolo:                   boolValueOrFalse(row["is_solo"]),
		ShipTypeID:               int64OrZero(row["ship_type_id"]),
		ShipName:                 stringOrEmpty(row["ship_name"]),
		ShipGroupID:              int64OrZero(row["ship_group_id"]),
		ShipGroupName:            stringOrEmpty(row["ship_group_name"]),
		VictimCharacterID:        int64OrZero(row["victim_character_id"]),
		VictimCharacterName:      stringOrEmpty(row["victim_character_name"]),
		VictimCorporationID:      int64OrZero(row["victim_corporation_id"]),
		VictimCorporationName:    stringOrEmpty(row["victim_corporation_name"]),
		VictimAllianceID:         int64OrZero(row["victim_alliance_id"]),
		VictimAllianceName:       stringOrEmpty(row["victim_alliance_name"]),
		FinalBlowCharacterID:     int64OrZero(row["final_blow_character_id"]),
		FinalBlowCharacterName:   stringOrEmpty(row["final_blow_character_name"]),
		FinalBlowCorporationID:   int64OrZero(row["final_blow_corporation_id"]),
		FinalBlowCorporationName: stringOrEmpty(row["final_blow_corporation_name"]),
		FinalBlowAllianceID:      int64OrZero(row["final_blow_alliance_id"]),
		FinalBlowAllianceName:    stringOrEmpty(row["final_blow_alliance_name"]),
		FinalBlowShipTypeID:      int64OrZero(row["final_blow_ship_type_id"]),
		FinalBlowShipName:        stringOrEmpty(row["final_blow_ship_name"]),
		SolarSystemID:            int64OrZero(row["solar_system_id"]),
		SolarSystemName:          stringOrEmpty(row["solar_system_name"]),
		RegionID:                 int64OrZero(row["region_id"]),
		RegionName:               stringOrEmpty(row["region_name"]),
	}
	if value, ok := float64Value(row["solar_system_security"]); ok {
		result.SolarSystemSecurity = &value
	}
	return result
}

type EntityTopCollection struct {
	Characters   []TopEntry `json:"characters"`
	Corporations []TopEntry `json:"corporations"`
	Alliances    []TopEntry `json:"alliances"`
}

type EntityTopLists struct {
	Killed   EntityTopCollection `json:"killed"`
	KilledBy EntityTopCollection `json:"killedBy"`
}

type EntityDashboardStats struct {
	Kills          int64   `json:"kills"`
	Losses         int64   `json:"losses"`
	Efficiency     int64   `json:"efficiency"`
	ISKDestroyed   float64 `json:"isk_destroyed"`
	ISKLost        float64 `json:"isk_lost"`
	ISKEfficiency  int64   `json:"isk_efficiency"`
	SoloKills      int64   `json:"solo_kills"`
	SoloLosses     int64   `json:"solo_losses"`
	NPCLosses      int64   `json:"npc_losses"`
	BlobFactor     float64 `json:"blob_factor"`
	ActiveTimezone string  `json:"active_timezone"`
	FinalBlows     int64   `json:"final_blows"`
	Points         int64   `json:"points"`
}

type EntityShipEntry struct {
	ShipTypeID int64   `json:"ship_type_id"`
	ShipName   string  `json:"ship_name"`
	Count      float64 `json:"count"`
}

type EntityDashboard struct {
	Stats                 EntityDashboardStats `json:"stats"`
	HeatMap               map[string]int64     `json:"heatMap"`
	TopShipsUsed          []EntityShipEntry    `json:"topShipsUsed"`
	TopShipsLost          []EntityShipEntry    `json:"topShipsLost"`
	FliesWithCorporations []TopEntry           `json:"fliesWithCorporations"`
	FliesWithAlliances    []TopEntry           `json:"fliesWithAlliances"`
	DiesToCorporations    []TopEntry           `json:"diesToCorporations"`
	DiesToAlliances       []TopEntry           `json:"diesToAlliances"`
}

type EntityTopData struct {
	CharactersByKills    []TopEntry `json:"charactersByKills"`
	CharactersByPoints   []TopEntry `json:"charactersByPoints"`
	CharactersByISK      []TopEntry `json:"charactersByIsk"`
	SoloKillers          []TopEntry `json:"soloKillers"`
	CorporationsByKills  []TopEntry `json:"corporationsByKills"`
	AchievementPoints    []TopEntry `json:"achievementPoints"`
	RecentMembers        []TopEntry `json:"recentMembers"`
	ShipsUsed            []TopEntry `json:"shipsUsed"`
	Systems              []TopEntry `json:"systems"`
	Constellations       []TopEntry `json:"constellations"`
	Regions              []TopEntry `json:"regions"`
	KilledCorporations   []TopEntry `json:"killedCorporations"`
	KilledAlliances      []TopEntry `json:"killedAlliances"`
	KilledByCorporations []TopEntry `json:"killedByCorporations"`
	KilledByAlliances    []TopEntry `json:"killedByAlliances"`
}

type EntityAchievement struct {
	ID              string  `json:"achievement_id"`
	Name            string  `json:"name"`
	Description     string  `json:"description"`
	Category        string  `json:"category"`
	Rarity          string  `json:"rarity"`
	Type            string  `json:"type"`
	PointsModifier  string  `json:"points_modifier"`
	CurrentCount    int64   `json:"current_count"`
	Threshold       int64   `json:"threshold"`
	NextThreshold   int64   `json:"next_threshold"`
	Level           int64   `json:"level"`
	MaxLevel        int64   `json:"max_level"`
	LevelThresholds []int64 `json:"level_thresholds"`
	IsCompleted     bool    `json:"is_completed"`
	Points          int64   `json:"points"`
	CompletedAt     string  `json:"completed_at"`
}

type EntityMember struct {
	CharacterID    int64   `json:"character_id"`
	CorporationID  int64   `json:"corporation_id"`
	Name           string  `json:"name"`
	SecurityStatus float64 `json:"security_status"`
	LastActive     string  `json:"last_active"`
	Kills90D       int64   `json:"kills_90d"`
	Losses90D      int64   `json:"losses_90d"`
	IsFC           bool    `json:"is_fc"`
	IsLogi         bool    `json:"is_logi"`
	IsCapitalPilot bool    `json:"is_capital_pilot"`
}

type EntityMembersData struct {
	Members []EntityMember `json:"members"`
	Total   int64          `json:"total"`
	Page    int            `json:"page"`
	Limit   int            `json:"limit"`
}

type EntityCorporation struct {
	CorporationID int64       `json:"corporation_id"`
	Name          string      `json:"name"`
	Ticker        string      `json:"ticker"`
	MemberCount   int64       `json:"member_count"`
	Palette       *TopPalette `json:"palette"`
}

type EntityCorporationsData struct {
	Corporations []EntityCorporation `json:"corporations"`
	Total        int64               `json:"total"`
}

type EntityBattleEntry struct {
	BattleID            int64              `json:"battle_id"`
	SolarSystemID       int64              `json:"solar_system_id"`
	SolarSystemName     string             `json:"solar_system_name"`
	SolarSystemSecurity float64            `json:"solar_system_security"`
	RegionID            int64              `json:"region_id"`
	RegionName          string             `json:"region_name"`
	StartTime           string             `json:"start_time"`
	DurationMinutes     int64              `json:"duration_minutes"`
	KillCount           int64              `json:"kill_count"`
	TotalISKDestroyed   float64            `json:"total_isk_destroyed"`
	IsMultiParty        bool               `json:"is_multi_party"`
	Teams               []EntityBattleTeam `json:"teams"`
}

type EntityBattleTeam struct {
	AllianceCount     int64                      `json:"alliance_count"`
	TotalKills        int64                      `json:"total_kills"`
	TotalISKDestroyed float64                    `json:"total_isk_destroyed"`
	TopAlliances      []EntityBattleOrganization `json:"top_alliances"`
}

type EntityBattleOrganization struct {
	AllianceID      int64  `json:"alliance_id"`
	AllianceName    string `json:"alliance_name"`
	CorporationID   int64  `json:"corporation_id"`
	CorporationName string `json:"corporation_name"`
}

type EntityBattlesData struct {
	Battles []EntityBattleEntry `json:"battles"`
	Page    int                 `json:"page"`
}

type EntityWarSide struct {
	ID           int64   `json:"id"`
	Type         string  `json:"type"`
	Name         string  `json:"name"`
	ISKDestroyed float64 `json:"isk_destroyed"`
	ShipsKilled  int64   `json:"ships_killed"`
}

type EntityWarEntry struct {
	WarID         int64         `json:"war_id"`
	Aggressor     EntityWarSide `json:"aggressor"`
	Defender      EntityWarSide `json:"defender"`
	Started       string        `json:"started"`
	Finished      string        `json:"finished"`
	Mutual        bool          `json:"mutual"`
	OpenForAllies bool          `json:"open_for_allies"`
}

type EntityWarsData struct {
	Wars []EntityWarEntry `json:"wars"`
	Page int              `json:"page"`
}

type EntityCampaignSide struct {
	SideIndex    int64       `json:"side_index"`
	Name         string      `json:"name"`
	Kills        int64       `json:"kills"`
	Losses       int64       `json:"losses"`
	ISKDestroyed float64     `json:"isk_destroyed"`
	ISKLost      float64     `json:"isk_lost"`
	Palette      *TopPalette `json:"palette"`
	Entities     []struct {
		EntityType int   `json:"entity_type"`
		EntityID   int64 `json:"entity_id"`
	} `json:"entities"`
}

type EntityCampaignEntry struct {
	CampaignID  string `json:"campaign_id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Mode        string `json:"mode"`
	Status      int    `json:"status"`
	Visibility  int    `json:"visibility"`
	StartTime   string `json:"start_time"`
	EndTime     string `json:"end_time"`
	Creator     struct {
		CharacterID int64  `json:"character_id"`
		Name        string `json:"name"`
	} `json:"creator"`
	Totals *struct {
		KillCount    int64   `json:"killCount"`
		ISKDestroyed float64 `json:"iskDestroyed"`
	} `json:"totals"`
	Location struct {
		SystemIDs        []int64 `json:"systemIds"`
		ConstellationIDs []int64 `json:"constellationIds"`
		RegionIDs        []int64 `json:"regionIds"`
	} `json:"location"`
	Sides []EntityCampaignSide `json:"sides"`
}

type EntityCampaignsData struct {
	Campaigns []EntityCampaignEntry `json:"campaigns"`
	HasMore   bool                  `json:"hasMore"`
	Page      int                   `json:"page"`
}

type EntityIntelPeer struct {
	ID               int64  `json:"id"`
	Name             string `json:"name"`
	Count            int64  `json:"count"`
	CorpName         string `json:"corp_name"`
	AllianceName     string `json:"alliance_name"`
	SharedEnemyKills int64  `json:"shared_enemy_kills"`
	Total            int64  `json:"total"`
	ActiveCharacters int64  `json:"active_characters"`
	LeftAt           string `json:"left_at"`
	JoinedAt         string `json:"joined_at"`
}

type EntityIntelData struct {
	Playstyle struct {
		Solo         int64   `json:"solo"`
		SmallGang    int64   `json:"small_gang"`
		MidGang      int64   `json:"mid_gang"`
		Fleet        int64   `json:"fleet"`
		Blob         int64   `json:"blob"`
		TotalKills   int64   `json:"total_kills"`
		AvgFleetSize float64 `json:"avg_fleet_size"`
	} `json:"playstyle"`
	FC struct {
		Likelihood string `json:"likelihood"`
	} `json:"fc"`
	DominantStyle string            `json:"dominant_style"`
	CapitalPilot  bool              `json:"capital_pilot"`
	IsLogi        bool              `json:"is_logi"`
	AWOXKills     int64             `json:"awox_kills"`
	CynoDeaths    int64             `json:"cyno_deaths"`
	Bait          string            `json:"bait"`
	BaitCount     int64             `json:"bait_count"`
	ShipsFlown    []TopEntry        `json:"ships_flown"`
	ShipsLost     []TopEntry        `json:"ships_lost"`
	Targets       []TopEntry        `json:"targets"`
	FleetPartners []EntityIntelPeer `json:"fleet_partners"`
	ActiveMembers struct {
		Days7  int64 `json:"days_7"`
		Days30 int64 `json:"days_30"`
		Days90 int64 `json:"days_90"`
	} `json:"activeMembers"`
	Census struct {
		Total int64 `json:"total"`
		FCs   int64 `json:"fcs"`
		Logis int64 `json:"logis"`
		Caps  int64 `json:"caps"`
	} `json:"census"`
	Allies           []EntityIntelPeer `json:"allies"`
	Enemies          []EntityIntelPeer `json:"enemies"`
	HuntingGrounds   []EntityIntelPeer `json:"huntingGrounds"`
	RecentDepartures []EntityIntelPeer `json:"recentDepartures"`
	RecentJoins      []EntityIntelPeer `json:"recentJoins"`
}

type EntityFactionSideStats struct {
	SystemsControlled int64 `json:"systems_controlled"`
	Pilots            int64 `json:"pilots"`
	KillsYesterday    int64 `json:"kills_yesterday"`
	KillsLastWeek     int64 `json:"kills_last_week"`
	VPLastWeek        int64 `json:"vp_last_week"`
}

type EntityFactionZoneStats struct {
	Contested  int64 `json:"contested"`
	Vulnerable int64 `json:"vulnerable"`
}

type EntityFactionFlip struct {
	SolarSystemID int64  `json:"solar_system_id"`
	SystemName    string `json:"system_name"`
	NewFactionID  int64  `json:"new_faction_id"`
	OldFactionID  int64  `json:"old_faction_id"`
	FlippedAt     string `json:"flipped_at"`
}

type EntityFactionOverview struct {
	Matchup      string
	Side         int
	FactionStats struct {
		Side1 EntityFactionSideStats `json:"side1"`
		Side2 EntityFactionSideStats `json:"side2"`
	} `json:"factionStats"`
	Warzone struct {
		TotalSystems int64                  `json:"total_systems"`
		Side1        EntityFactionZoneStats `json:"side1"`
		Side2        EntityFactionZoneStats `json:"side2"`
	} `json:"warzone"`
	FlipDays []struct {
		Items []EntityFactionFlip `json:"items"`
	} `json:"flipDays"`
	Leaderboards struct {
		Characters struct {
			Side1 []struct {
				ID    int64  `json:"id"`
				Name  string `json:"name"`
				Kills int64  `json:"kills"`
			} `json:"side1"`
			Side2 []struct {
				ID    int64  `json:"id"`
				Name  string `json:"name"`
				Kills int64  `json:"kills"`
			} `json:"side2"`
		} `json:"characters"`
	} `json:"leaderboards"`
}

type EntityFactionMilitiaCorp struct {
	ID     int64
	Name   string
	Pilots int
}

func (r *HomepageReader) EntityFactionOverview(ctx context.Context, id int64) (EntityFactionOverview, error) {
	if r == nil || r.db == nil {
		return EntityFactionOverview{}, fmt.Errorf("faction database is not configured")
	}
	var matchup factionWarMatchup
	side := 0
	for _, candidate := range factionWarMatchups {
		if int64(candidate.Side1.ID) == id {
			matchup, side = candidate, 1
			break
		}
		if int64(candidate.Side2.ID) == id {
			matchup, side = candidate, 2
			break
		}
	}
	if side == 0 {
		return EntityFactionOverview{}, fmt.Errorf("faction has no warzone")
	}
	key := fmt.Sprintf("faction-overview:%d", id)
	return cachedHomepage(ctx, r, key, 2*time.Minute, func(ctx context.Context) (EntityFactionOverview, error) {
		value, err := loadFactionWarOverview(ctx, r.db, matchup, "last_week")
		if err != nil {
			return EntityFactionOverview{}, err
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return EntityFactionOverview{}, err
		}
		result := EntityFactionOverview{Matchup: matchup.Slug, Side: side}
		err = json.Unmarshal(encoded, &result)
		return result, err
	})
}

func (r *HomepageReader) EntityIntel(ctx context.Context, kind string, id int64, days int) (EntityIntelData, error) {
	if r == nil || r.db == nil || (kind != entityPageCharacter && kind != entityPageCorporation && kind != entityPageAlliance) ||
		id < 1 || id > 2_147_483_647 || (days != 0 && days != 14 && days != 30 && days != 90 && days != 180 && days != 365) {
		return EntityIntelData{}, fmt.Errorf("invalid entity intel options")
	}
	if kind != entityPageCharacter {
		days = 90
	}
	key := fmt.Sprintf("entity-intel:%s:%d:%d", kind, id, days)
	return cachedHomepage(ctx, r, key, time.Hour, func(ctx context.Context) (EntityIntelData, error) {
		query := url.Values{"days": {strconv.Itoa(days)}}
		value, err := loadEntityPageIntel(ctx, Options{DB: r.db, Graph: r.graph}, kind, id, &legacyRequest{Query: query})
		if err != nil {
			return EntityIntelData{}, err
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return EntityIntelData{}, err
		}
		var result EntityIntelData
		err = json.Unmarshal(encoded, &result)
		return result, err
	})
}

func entityConflictRequest(query url.Values) *legacyRequest {
	return &legacyRequest{Query: query}
}

func entityConflictDecode[T any](payload legacyPayload) (T, error) {
	var result T
	encoded, err := json.Marshal(payload.Body)
	if err != nil {
		return result, err
	}
	err = json.Unmarshal(encoded, &result)
	return result, err
}

func (r *HomepageReader) EntityBattles(ctx context.Context, kind string, id int64, page int) (EntityBattlesData, error) {
	if r == nil || r.db == nil || (kind != entityPageCharacter && kind != entityPageCorporation && kind != entityPageAlliance && kind != "system" && kind != "region" && kind != "constellation") || id < 1 || id > 2_147_483_647 || page < 1 || page > 1_000_000 {
		return EntityBattlesData{}, fmt.Errorf("invalid entity battle options")
	}
	if kind == entityPageCharacter {
		corporation, err := cachedHomepage(ctx, r, fmt.Sprintf("entity-battle-corp:%d", id), time.Minute, func(ctx context.Context) (int64, error) {
			var corporation int64
			err := r.db.QueryRow(ctx, "SELECT COALESCE(corporation_id, 0) FROM characters WHERE character_id = $1", id).Scan(&corporation)
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, nil
			}
			return corporation, err
		})
		if err != nil {
			return EntityBattlesData{}, err
		}
		if corporation <= 0 {
			return EntityBattlesData{Battles: []EntityBattleEntry{}, Page: page}, nil
		}
		kind, id = entityPageCorporation, corporation
	}
	key := fmt.Sprintf("entity-battles:%s:%d:%d", kind, id, page)
	return cachedHomepage(ctx, r, key, time.Minute, func(ctx context.Context) (EntityBattlesData, error) {
		if kind == entityPageCorporation || kind == entityPageAlliance {
			return loadEntityBattleCards(ctx, r.db, kind, id, min(page, conflictMaximumPage))
		}
		query := url.Values{"page": {strconv.Itoa(page)}, "limit": {"50"}, kind + "Id": {strconv.FormatInt(id, 10)}}
		payload, err := readConflictBattles(Options{DB: r.db}, false)(ctx, entityConflictRequest(query))
		if err != nil {
			return EntityBattlesData{}, err
		}
		return entityConflictDecode[EntityBattlesData](payload)
	})
}

func (r *HomepageReader) EntityWars(ctx context.Context, kind string, id int64, page int, sortBy string) (EntityWarsData, error) {
	if r == nil || r.db == nil || (kind != entityPageCharacter && kind != entityPageCorporation && kind != entityPageAlliance) || id < 1 || id > 2_147_483_647 || page < 1 || page > 1_000_000 || (sortBy != "recent" && sortBy != "kills" && sortBy != "isk") {
		return EntityWarsData{}, fmt.Errorf("invalid entity war options")
	}
	key := fmt.Sprintf("entity-wars:%s:%d:%d:%s", kind, id, page, sortBy)
	return cachedHomepage(ctx, r, key, time.Minute, func(ctx context.Context) (EntityWarsData, error) {
		query := url.Values{"page": {strconv.Itoa(page)}, "limit": {"50"}, "sort": {sortBy}, kind + "Id": {strconv.FormatInt(id, 10)}}
		payload, err := conflictWarsHandler(Options{DB: r.db})(ctx, entityConflictRequest(query))
		if err != nil {
			return EntityWarsData{}, err
		}
		return entityConflictDecode[EntityWarsData](payload)
	})
}

func (r *HomepageReader) EntityCampaigns(ctx context.Context, kind string, id int64, page int) (EntityCampaignsData, error) {
	if r == nil || r.db == nil || (kind != entityPageCharacter && kind != entityPageCorporation && kind != entityPageAlliance) || id < 1 || id > 2_147_483_647 || page < 1 || page > 1_000_000 {
		return EntityCampaignsData{}, fmt.Errorf("invalid entity campaign options")
	}
	key := fmt.Sprintf("entity-campaigns:%s:%d:%d", kind, id, page)
	return cachedHomepage(ctx, r, key, time.Minute, func(ctx context.Context) (EntityCampaignsData, error) {
		query := url.Values{"page": {strconv.Itoa(page)}, "entityType": {kind}, "entityId": {strconv.FormatInt(id, 10)}}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://eve-kill.com/api/campaigns?"+query.Encode(), nil)
		if err != nil {
			return EntityCampaignsData{}, err
		}
		legacy := &legacyRequest{Huma: humago.NewContext(nil, request, httptest.NewRecorder()), Query: query}
		// Public campaign cards can share the established listing logic. A
		// session-aware reader will be needed before private campaigns have parity.
		service := &campaignService{auth: &authService{now: time.Now}, db: r.db}
		payload, err := service.campaignListHandler(false)(ctx, legacy)
		if err != nil {
			return EntityCampaignsData{}, err
		}
		return entityConflictDecode[EntityCampaignsData](payload)
	})
}

func (r *HomepageReader) EntityMembers(ctx context.Context, kind string, id int64, page int, sortBy string, activity int, corporationID int64) (EntityMembersData, error) {
	if r == nil || r.db == nil || (kind != entityPageCorporation && kind != entityPageAlliance) ||
		id < 1 || id > 2_147_483_647 || page < 1 || page > 1_000_000 ||
		(sortBy != "name" && sortBy != "last_active" && sortBy != "security_status") ||
		(activity != 0 && activity != 7 && activity != 30 && activity != 90) ||
		corporationID < 0 || corporationID > 2_147_483_647 || kind == entityPageCorporation && corporationID != 0 {
		return EntityMembersData{}, fmt.Errorf("invalid entity member options")
	}
	key := fmt.Sprintf("entity-members:%s:%d:%d:%s:%d:%d", kind, id, page, sortBy, activity, corporationID)
	return cachedHomepage(ctx, r, key, 2*time.Minute, func(ctx context.Context) (EntityMembersData, error) {
		query := url.Values{"page": {strconv.Itoa(page)}, "limit": {"100"}, "sort": {sortBy}}
		if activity > 0 {
			query.Set("activity", strconv.Itoa(activity))
		}
		if corporationID > 0 {
			query.Set("corporation_id", strconv.FormatInt(corporationID, 10))
		}
		value, err := loadEntityPageMembers(ctx, Options{DB: r.db, Graph: r.graph}, kind, id, &legacyRequest{Query: query})
		if err != nil {
			return EntityMembersData{}, err
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return EntityMembersData{}, err
		}
		var result EntityMembersData
		err = json.Unmarshal(encoded, &result)
		return result, err
	})
}

func (r *HomepageReader) EntityCorporations(ctx context.Context, id int64, sortBy, direction string) (EntityCorporationsData, error) {
	if r == nil || r.db == nil || id < 1 || id > 2_147_483_647 ||
		(sortBy != "name" && sortBy != "members") || (direction != "asc" && direction != "desc") {
		return EntityCorporationsData{}, fmt.Errorf("invalid alliance corporation options")
	}
	key := fmt.Sprintf("entity-corporations:%d:%s:%s", id, sortBy, direction)
	return cachedHomepage(ctx, r, key, 2*time.Minute, func(ctx context.Context) (EntityCorporationsData, error) {
		query := url.Values{"sort": {sortBy}, "dir": {direction}}
		value, err := loadEntityPageCorporations(ctx, Options{DB: r.db}, entityPageAlliance, id, &legacyRequest{Query: query})
		if err != nil {
			return EntityCorporationsData{}, err
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return EntityCorporationsData{}, err
		}
		var result EntityCorporationsData
		err = json.Unmarshal(encoded, &result)
		return result, err
	})
}

// EntityAchievements returns the character's award progress, including
// unstarted definitions so the filter controls have the full catalogue.
func (r *HomepageReader) EntityAchievements(ctx context.Context, id int64) ([]EntityAchievement, error) {
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("entity database is not configured")
	}
	if id < 1 || id > 2_147_483_647 {
		return nil, fmt.Errorf("invalid character ID")
	}
	// Only the earned progress varies by character. Keep the common catalogue
	// out of per-character cache entries and expand it on a request-owned slice.
	key := fmt.Sprintf("entity-achievement-progress:%d", id)
	awards, err := cachedHomepage(ctx, r, key, 2*time.Minute, func(ctx context.Context) ([]characterAward, error) {
		return readCharacterAwards(ctx, r.db, id)
	})
	if err != nil {
		return nil, err
	}
	return entityAchievementCatalogue(awards), nil
}

// EntityTop reads one independently selectable Top-tab slice.
func (r *HomepageReader) EntityTop(ctx context.Context, kind string, id int64, slice, days string) (EntityTopData, error) {
	if r == nil || r.db == nil {
		return EntityTopData{}, fmt.Errorf("entity database is not configured")
	}
	entityType, ok := entityPageStatsType(kind)
	if !ok || id < 1 || id > 2_147_483_647 || (slice != "left" && slice != "right") {
		return EntityTopData{}, fmt.Errorf("invalid entity top options")
	}
	period := entityTopPeriod{}
	//nolint:misspell // alltime is the established public query value.
	if days == "alltime" && slice == "right" {
		period.AllTime = true
	} else {
		value, err := strconv.ParseFloat(days, 64)
		if err != nil || value < 1.0/24 || value > 365 {
			return EntityTopData{}, fmt.Errorf("invalid entity top period")
		}
		period.Days = value
	}
	key := fmt.Sprintf("entity-top:%s:%d:%s:%s", kind, id, slice, days)
	return cachedHomepage(ctx, r, key, 5*time.Minute, func(ctx context.Context) (EntityTopData, error) {
		value, err := loadEntityTop(ctx, r.db, kind, entityType, id, slice, period)
		if err != nil {
			return EntityTopData{}, err
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return EntityTopData{}, err
		}
		var result EntityTopData
		if err := json.Unmarshal(encoded, &result); err != nil {
			return EntityTopData{}, err
		}
		return result, nil
	})
}

// EntityDashboard uses the same windowed stats/breakdown loader as Nuxt's
// dashboard API, with a small cache for repeat page and period requests.
func (r *HomepageReader) EntityDashboard(ctx context.Context, kind string, id int64, days int) (EntityDashboard, error) {
	return r.entityDashboard(ctx, kind, id, days, false)
}

// EntityDashboardForPage loads the statistics displayed by the HTML dashboard.
func (r *HomepageReader) EntityDashboardForPage(ctx context.Context, kind string, id int64, days int) (EntityDashboard, error) {
	return r.entityDashboard(ctx, kind, id, days, true)
}

func (r *HomepageReader) entityDashboard(ctx context.Context, kind string, id int64, days int, forPage bool) (EntityDashboard, error) {
	if r == nil || r.db == nil {
		return EntityDashboard{}, fmt.Errorf("entity database is not configured")
	}
	entityType, ok := entityPageStatsType(kind)
	if !ok || id < 1 || id > 2_147_483_647 ||
		(days != 0 && days != 14 && days != 30 && days != 90 && days != 180 && days != 365) {
		return EntityDashboard{}, fmt.Errorf("invalid entity dashboard options")
	}
	prefix := "entity-dashboard"
	// Organization pages display all fields of the typed dashboard, so both
	// readers can reuse the same cached response.
	if forPage && kind == entityPageCharacter {
		prefix = "entity-dashboard-page"
	}
	key := fmt.Sprintf("%s:%s:%d:%d", prefix, kind, id, days)
	return cachedHomepage(ctx, r, key, 2*time.Minute, func(ctx context.Context) (EntityDashboard, error) {
		value, err := readEntityDashboardStats(ctx, r.db, kind, entityType, id, days, entityPageDaysWindow(days), forPage)
		if err != nil {
			return EntityDashboard{}, err
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return EntityDashboard{}, err
		}
		var result EntityDashboard
		if err := json.Unmarshal(encoded, &result); err != nil {
			return EntityDashboard{}, err
		}
		return result, nil
	})
}

// EntityTopLists serves the lazy desktop sidebars on entity kill tabs.
func (r *HomepageReader) EntityTopLists(ctx context.Context, kind string, id int64, days int) (EntityTopLists, error) {
	if r == nil || r.db == nil {
		return EntityTopLists{}, fmt.Errorf("entity database is not configured")
	}
	if (kind != entityPageCharacter && kind != entityPageCorporation && kind != entityPageAlliance) ||
		id < 1 || id > 2_147_483_647 || days < 0 || days > 365 {
		return EntityTopLists{}, fmt.Errorf("invalid entity top list options")
	}
	key := fmt.Sprintf("entity-top-lists:%s:%d:%d", kind, id, days)
	return cachedHomepage(ctx, r, key, 30*time.Minute, func(ctx context.Context) (EntityTopLists, error) {
		query := url.Values{"days": {strconv.Itoa(days)}}
		value, err := readEntityPageTopLists(ctx, Options{DB: r.db}, kind, id, &legacyRequest{Query: query}, false)
		if err != nil {
			return EntityTopLists{}, err
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return EntityTopLists{}, err
		}
		var result EntityTopLists
		if err := json.Unmarshal(encoded, &result); err != nil {
			return EntityTopLists{}, err
		}
		return result, nil
	})
}
