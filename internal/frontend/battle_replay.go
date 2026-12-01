package frontend

import (
	"strconv"
	"time"

	"github.com/eve-kill/shrike/internal/battle"
)

var battleReplayStarsHTML = staticLayoutFragment(battleReplayStars())

type battleReplayState struct {
	Start, End, Time int64
	SystemID         int64
	SystemName       string
	Selected         int64
	Systems          []battleShipGroup
	Totals           []battleLossTotal
	Unsided          battleLossTotal
	Occurred         int
	ISK              float64
	Positions        int
	SystemKills      int
	Celestials       int
}

func (v *battleDetailView) filterReplayLosses() {
	// Replay owns this decoded slice. Compact it in place without building
	// timeline bins, ship groups or ranked losses that the map never reads.
	var lookup battle.SideLookup
	if v.Filter.Side != nil {
		lookup = battle.NewSideLookup(v.Data.Sides)
	}
	kept := 0
	for i, k := range v.Replay.Kills {
		side := -1
		if v.Filter.Side != nil {
			side = lookup.VictimSide(k)
		}
		if v.Filter.Matches(k, side) {
			if kept != i {
				v.Replay.Kills[kept] = k
			}
			kept++
		}
	}
	v.Filtered = v.Replay.Kills[:kept]
}
func battleInitialReplay(v battleDetailView) battleReplayState {
	start, end := battleTimeMS(v.Data.Start), battleTimeMS(v.Data.End)
	start = max(start, min(battleFilterTime(v.Filter.From, start), end))
	end = max(start+1, min(end, battleFilterTime(v.Filter.To, end)))
	s := battleReplayState{Start: start, End: end, Time: start, Totals: make([]battleLossTotal, len(v.Data.Teams))}
	if at, e := strconv.ParseInt(v.Query.Get("at"), 10, 64); e == nil && at > 0 {
		s.Time = max(start, min(end, at))
	}
	s.Selected, _ = strconv.ParseInt(v.Query.Get("kill"), 10, 64)
	seen := map[int64]bool{}
	if len(v.Filtered) > 0 {
		s.SystemID = v.Filtered[0].SystemID
		s.SystemName = v.Filtered[0].SystemName
	}
	lookup := battle.NewSideLookup(v.Data.Sides)
	for _, k := range v.Filtered {
		if !seen[k.SystemID] {
			seen[k.SystemID] = true
			s.Systems = append(s.Systems, battleShipGroup{ID: k.SystemID, Name: k.SystemName})
		}
		if k.SystemID != s.SystemID {
			continue
		}
		s.SystemKills++
		if k.X != nil && k.Y != nil && k.Z != nil {
			s.Positions++
		}
		if battleTimeMS(k.Time) > s.Time {
			continue
		}
		s.Occurred++
		s.ISK += k.Value
		side := lookup.VictimSide(k)
		if side < 0 {
			s.Unsided.Count++
			s.Unsided.ISK += k.Value
		} else if side < len(s.Totals) {
			s.Totals[side].Count++
			s.Totals[side].ISK += k.Value
		}
	}
	for _, l := range v.Replay.Landmarks {
		if l.SystemID == s.SystemID {
			s.Celestials++
		}
	}
	return s
}

// The compact keys are private to the embedded replay script. The public
// replay API continues to use ReportLoss. The conversion below also ensures
// that fields and types in these two representations stay in sync.
type battleReplayWireKill struct {
	ID         int64    `json:"i"`
	Time       string   `json:"t"`
	SystemID   int64    `json:"s"`
	SystemName string   `json:"n,omitempty"`
	X          *float64 `json:"x,omitempty"`
	Y          *float64 `json:"y,omitempty"`
	Z          *float64 `json:"z,omitempty"`
	VictimName string   `json:"p,omitempty"`
	CorpID     int64    `json:"c"`
	AllianceID int64    `json:"a"`
	ShipName   string   `json:"h,omitempty"`
	ShipID     int64    `json:"v"`
	GroupID    int64    `json:"g"`
	GroupName  string   `json:"b,omitempty"`
	Value      float64  `json:"l"`
}

func battleReplayPayload(v battleDetailView, s battleReplayState) map[string]any {
	payload := map[string]any{"kills": v.Filtered, "landmarks": v.Replay.Landmarks, "team_entities": v.Data.Sides, "start": s.Start, "end": s.End, "time": s.Time, "selected": s.Selected}
	if v.LegacyTabWire {
		return payload
	}
	kills := make([]battleReplayWireKill, len(v.Filtered))
	for i := range v.Filtered {
		kills[i] = battleReplayWireKill(v.Filtered[i])
	}
	payload["format"] = 2
	payload["kills"] = kills
	return payload
}
func battleReplayClock(ms int64) string { return time.UnixMilli(ms).UTC().Format("15:04:05") }
