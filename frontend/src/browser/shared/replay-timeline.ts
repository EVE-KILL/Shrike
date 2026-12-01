import {bigKillClass, type ReplayKill} from '../../utils/map/replay'
import type {BattleSide} from '../../utils/battleExplorer'

export interface ReplayEvent {
    kill: ReplayKill
    time: number
    side: number
    totalIsk: number
    sideIsk: number
}

// The replay clock can jump in either direction. Count events at or before
// the clock, including every kill that shares its timestamp.
export function countThrough(events: readonly { time: number }[], time: number): number {
    let low = 0, high = events.length
    while (low < high) {
        const mid = Math.floor((low + high) / 2)
        if (events[mid].time <= time) low = mid + 1
        else high = mid
    }
    return low
}

export function buildReplayTimeline(kills: ReplayKill[], sides: BattleSide[]) {
    const corporations = new Map<number, number>(), alliances = new Map<number, number>()
    sides.forEach((side, i) => {
        for (const id of side.corps) if (!corporations.has(id)) corporations.set(id, i)
        for (const id of side.alliances) if (!alliances.has(id)) alliances.set(id, i)
    })
    const events: ReplayEvent[] = kills.map(kill => ({
        kill, time: Date.parse(kill.killmail_time),
        side: corporations.get(kill.victim_corporation_id ?? -1) ?? alliances.get(kill.victim_alliance_id ?? -1) ?? -1,
        totalIsk: 0, sideIsk: 0,
    })).sort((a, b) => a.time - b.time)
    const bySide: ReplayEvent[][] = Array.from({length: sides.length + 1}, () => [])
    const big: ReplayEvent[] = []
    let totalIsk = 0
    for (const event of events) {
        const side = bySide[event.side + 1]
        totalIsk += event.kill.total_value
        event.totalIsk = totalIsk
        event.sideIsk = (side.at(-1)?.sideIsk ?? 0) + event.kill.total_value
        side.push(event)
        if (bigKillClass(event.kill)) big.push(event)
    }
    return {events, bySide, big}
}
