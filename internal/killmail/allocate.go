package killmail

import (
	"math/big"
	"sort"
)

// DefaultParticipationBasisPoints reserves ten percent of a killmail's point
// pool for showing up. The remaining ninety percent follows damage dealt.
const DefaultParticipationBasisPoints int64 = 1_000

// PointParticipant is the player-visible information used to split a
// killmail's point pool. CharacterID zero identifies an NPC and is ignored.
type PointParticipant struct {
	CharacterID int32
	DamageDone  int64
	FinalBlow   bool
}

type pointCandidate struct {
	characterID int32
	damage      big.Int
	finalBlow   bool
	points      int64
	remainder   big.Int
}

// AllocatePoints splits pool between distinct player characters. A fixed
// participation reserve is shared equally and the rest follows damage dealt.
// Integer leftovers use largest-remainder allocation, so the returned shares
// always sum exactly to pool when at least one player participated.
func AllocatePoints(pool, participationBasisPoints int64, participants []PointParticipant) map[int32]int64 {
	if pool <= 0 {
		return map[int32]int64{}
	}
	// A lone player receives the whole pool, including when NPCs or several
	// rows for that player appear on the same killmail.
	var firstID int32
	multiplePlayers := false
	for _, p := range participants {
		if p.CharacterID == 0 {
			continue
		}
		if firstID != 0 && firstID != p.CharacterID {
			multiplePlayers = true
			break
		}
		firstID = p.CharacterID
	}
	if firstID == 0 {
		return map[int32]int64{}
	}
	if !multiplePlayers {
		return map[int32]int64{firstID: pool}
	}
	participationBasisPoints = min(10_000, max(0, participationBasisPoints))

	// The same map holds each character's slice index during merging and
	// their final share after sorting.
	result := make(map[int32]int64, len(participants))
	candidates := make([]pointCandidate, 0, len(participants))
	var totalDamage, damage big.Int
	for _, p := range participants {
		if p.CharacterID == 0 {
			continue
		}
		index, ok := result[p.CharacterID]
		if !ok {
			index = int64(len(candidates))
			result[p.CharacterID] = index
			candidates = append(candidates, pointCandidate{characterID: p.CharacterID})
		}
		candidate := &candidates[index]
		if p.DamageDone > 0 {
			damage.SetInt64(p.DamageDone)
			candidate.damage.Add(&candidate.damage, &damage)
			totalDamage.Add(&totalDamage, &damage)
		}
		candidate.finalBlow = candidate.finalBlow || p.FinalBlow
	}
	if totalDamage.Sign() == 0 {
		participationBasisPoints = 10_000
		totalDamage.SetInt64(1)
	}

	// share = pool * (reserve/n + damagePart*damage/totalDamage).
	// Keep the common factors and scratch integers for the whole fight.
	// Only the remainder needs independent storage for the tie-break below.
	n := int64(len(candidates))
	denominator := new(big.Int).Mul(big.NewInt(n), big.NewInt(10_000))
	denominator.Mul(denominator, &totalDamage)
	reserve := new(big.Int).Mul(big.NewInt(participationBasisPoints), &totalDamage)
	damageFactor := new(big.Int).Mul(big.NewInt(10_000-participationBasisPoints), big.NewInt(n))
	poolValue := big.NewInt(pool)
	var numerator, quotient big.Int
	var allocated int64
	for i := range candidates {
		candidate := &candidates[i]
		numerator.Mul(damageFactor, &candidate.damage)
		numerator.Add(&numerator, reserve)
		numerator.Mul(&numerator, poolValue)
		quotient.QuoRem(&numerator, denominator, &candidate.remainder)
		candidate.points = quotient.Int64()
		allocated += candidate.points
	}

	sort.Slice(candidates, func(i, j int) bool {
		if cmp := candidates[i].remainder.Cmp(&candidates[j].remainder); cmp != 0 {
			return cmp > 0
		}
		if cmp := candidates[i].damage.Cmp(&candidates[j].damage); cmp != 0 {
			return cmp > 0
		}
		if candidates[i].finalBlow != candidates[j].finalBlow {
			return candidates[i].finalBlow
		}
		return candidates[i].characterID < candidates[j].characterID
	})
	for i := int64(0); i < pool-allocated; i++ {
		candidates[i%n].points++
	}
	for i := range candidates {
		candidate := &candidates[i]
		result[candidate.characterID] = candidate.points
	}
	return result
}
