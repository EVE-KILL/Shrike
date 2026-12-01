package stats

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/eve-kill/shrike/internal/killmail"
)

func BenchmarkAccumulateFleet(b *testing.B) {
	// Use a real 296-attacker fight to exercise repeated hulls and multiple
	// corporations and alliances in their actual proportions.
	raw, err := os.ReadFile("../killmail/testdata/corpus/67076760.json")
	if err != nil {
		b.Fatal(err)
	}
	var mail killmail.ESIKillmail
	if err := json.Unmarshal(raw, &mail); err != nil {
		b.Fatal(err)
	}
	km := Killmail{
		KillmailID: mail.KillmailID, KillmailTime: mail.KillmailTime, SolarSystemID: mail.SolarSystemID,
		VictimCharacterID: mail.Victim.CharacterID, VictimCorporationID: mail.Victim.CorporationID,
		VictimAllianceID: mail.Victim.AllianceID, VictimShipTypeID: mail.Victim.ShipTypeID,
		AttackerCount: int64(len(mail.Attackers)),
	}
	attackers := make([]Attacker, len(mail.Attackers))
	for i, at := range mail.Attackers {
		attackers[i] = Attacker{
			CharacterID: at.CharacterID, CorporationID: at.CorporationID, AllianceID: at.AllianceID,
			ShipTypeID: at.ShipTypeID, FactionID: at.FactionID, DamageDone: int64(at.DamageDone), FinalBlow: at.FinalBlow,
		}
	}

	b.ReportAllocs()
	for b.Loop() {
		NewAccumulator().Add(km, attackers)
	}
}
