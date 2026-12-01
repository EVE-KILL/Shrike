package api

import (
	"testing"
	"time"
)

func TestEmptyMatchupKeepsMirrorAndStableTopFits(t *testing.T) {
	result := emptyMatchup(670, 670)
	if result["mirror"] != true || result["attacker_win_rate"] != float64(0) {
		t.Fatalf("result = %#v", result)
	}
	top, ok := result["top_fits"].([]map[string]any)
	if !ok || top == nil || len(top) != 0 {
		t.Fatalf("top_fits = %#v", result["top_fits"])
	}
}

func TestRoundMatchupUsesOneDecimalPlace(t *testing.T) {
	if got := roundMatchup(2.0 / 3.0 * 100); got != 66.7 {
		t.Fatalf("roundMatchup = %v, want 66.7", got)
	}
}

func TestMatchupCountsEachRecentSoloLossOnce(t *testing.T) {
	ctx, pool := localAPITestPool(t, "shrike_matchup_")
	cutoff := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	if _, err := pool.Exec(ctx, `
		INSERT INTO killmails (killmail_id, killmail_time, victim_ship_type_id, is_solo, killmail_hash, solar_system_id)
		VALUES (100, $1, 587, true, 'first', 1),
		       (90, $1::timestamptz + interval '1 day', 587, true, 'second', 1),
		       (110, $1, 587, false, 'fleet', 1),
		       (120, $1::timestamptz - interval '1 second', 587, true, 'expired', 1),
		       (130, $1, 587, true, 'npc', 1),
		       (140, $1, 593, true, 'reverse', 1),
		       (150, $1, 587, true, 'mirror', 1),
		       (160, $1, 587, true, 'unfitted', 1)`, cutoff); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO killmail_attackers (killmail_id, killmail_time, attacker_index, character_id, ship_type_id)
		SELECT killmail_id, killmail_time, 0,
		       CASE WHEN killmail_id <> 130 THEN 90001 END,
		       CASE WHEN killmail_id IN (140, 150) THEN 587 ELSE 593 END
		FROM killmails`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO killmail_attackers (killmail_id, killmail_time, attacker_index, character_id, ship_type_id)
		VALUES (100, $1, 1, 90002, 593)`, cutoff); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO fittings (fit_hash, family_hash, ship_type_id)
		VALUES ('variant-a', 'family', 587), ('variant-b', 'family', 587);
		INSERT INTO killmail_fittings (killmail_id, kill_time, fit_hash, ship_type_id)
		SELECT killmail_id, killmail_time, CASE WHEN killmail_id = 90 THEN 'variant-b' ELSE 'variant-a' END, victim_ship_type_id
		FROM killmails WHERE killmail_id <> 160`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ loser, winner, want int64 }{
		{587, 593, 3}, {593, 587, 1}, {587, 587, 1}, {587, 999, 0}, {999, 587, 0},
	} {
		got, err := loadMatchupWins(ctx, pool, tc.loser, tc.winner, cutoff)
		if got != tc.want || err != nil {
			t.Errorf("losses of %d to %d = %d, want %d, err = %v", tc.loser, tc.winner, got, tc.want, err)
		}
	}
	families, err := loadMatchupFitFamilies(ctx, pool, 593, 587, cutoff)
	if err != nil {
		t.Fatal(err)
	}
	if len(families) != 1 || matchupInt(families[0], "uses") != 2 ||
		matchupString(families[0], "family_hash") != "family" ||
		matchupString(families[0], "canonical_fit_hash") != "variant-a" {
		t.Fatalf("unexpected fit families: %#v", families)
	}
}
