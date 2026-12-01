# Cache architecture

Shrike uses one shared Valkey and process-local caches. River stores all queue
state in Postgres.

The process-local cache is level 1 (L1). It uses a least recently used (LRU)
eviction policy. The shared Valkey cache is level 2 (L2).

## Contract

Application programming interface (API) reads use this order:

1. Read the process-local LRU.
2. Read the shared Valkey cache.
3. Read the source.
4. Write a source response to both cache tiers.

An L2 hit enters L1 for the remaining Valkey time to live. An L1 entry cannot
outlive its matching L2 entry.

Explicit invalidation removes matching entries from both tiers.

EVE Swagger Interface (ESI) reads use the same L1 and L2 order. Expired ESI
entries keep their entity tag for conditional requests.

Image responses use a separate process-local LRU. Backblaze B2 is the shared
image store.

## Response directives

Cloudflare is the tier in front of the origin. It reads the `Cache-Control`
header on each response.

A cached route derives its directives from the time to live that stores the
entry:

- `s-maxage` equals the time to live.
- `stale-while-revalidate` equals the time to live.
- `max-age` is one quarter of the time to live, and never below 30 seconds.

The origin and Cloudflare then expire together. A shared cache that outlives
the stored entry serves a body the origin has already replaced.

Three route groups set their own directives instead. Killmail details, battle
reports, and the static data export (SDE) use route-specific freshness policies.

`sharedCacheControl` in `internal/api/cache.go` builds the derived value.
`routeJSONCache` in `internal/api/route_cache.go` takes the value per route.

## Prepared battle reports

Postgres stores prepared report details, chart summaries, and replay losses by
battle ID. River workers prepare the snapshots and publish each completed
report in a single statement. Replay landmarks are cached by solar system.
Reports without a prepared version use the existing reader during the backfill.

When a visitor opens a battle from a killmail, the seed lookup caches the
saved battle ID or the exact detected time range. Killmails that resolve to
the same fight share the participant data. Boundary detection reads times
from the system/time index before loading the selected fight. A manual battle
save invalidates seed lookups so a newly saved report can take precedence.

The detector retains the existing ID when it updates a fight. When two fights
merge, the retired ID resolves to the surviving battle. Recent killmail inserts
mark their system and UTC day for refresh. The scheduled fourteen-day repair
continues to run. A completed refresh replaces the prior report once the new
data is ready.

Apply migrations 31 and 32 before deploying code that reads prepared reports.
Battle changes enqueue report jobs in the same Postgres transaction. Archive
batches use lower queue priority so live updates can run ahead of them.

All seven prepared tabs support shared HTML caching for successful, anonymous,
query-free visits on the canonical host. Recent and custom reports use a
one-minute TTL. For archived reports, comments use one minute, intel uses five
minutes, and the other tabs use fifteen minutes. Private fragments reuse the
same underlying battle data. Large composition views serve the initial pilot
rows in HTML and fetch the cached roster on interaction.

Each serve process admits up to eight battle page or fragment renders at once.
At most two of those can perform on-demand detection from killmails. Excess
requests receive an uncached 503 with a short `Retry-After`, leaving capacity
for saved reports and other routes. Edge policy and its rollback are recorded
in the production infrastructure repository.

## Defaults

`API_CACHE_BYTES` sets the L1 API response limit. The default is 256 MiB.

`IMAGE_CACHE_BYTES` sets the image response limit. The default is 1 GiB.

Each limit applies to one `serve` process. The process does not reserve this
memory at startup.

Set either value to `0` to disable that local cache.

The shared Valkey uses the `REDIS_HOST`, `REDIS_PORT`, `REDIS_PASSWORD`, and
`REDIS_DB` settings.

Use an `allkeys-lru` eviction policy when Valkey has a memory limit. Recently
used coordination keys then compete with response entries by recency.

## Key roles

Valkey stores these types of data:

- API and ESI response cache entries.
- ESI rate-limit and pause state.
- Short-lived locks and request claims.
- EVE single sign-on flow state.
- WebSocket and ticker publish/subscribe messages.
- Current status and ephemeral announcements.

Valkey does not store River jobs, retries, schedules, or queue history.

## Failure modes

An L1 miss reads Valkey.

A Valkey cache miss reads the source.

A Valkey outage does not make a cached API response invalid. The current
process can still serve an unexpired L1 entry.

A Valkey write failure does not fail a completed request. Another instance can
read the source again.

An application restart clears L1. Valkey can repopulate the new process.

A Valkey restart clears shared cache and coordination state. The application
rebuilds this data from the source or its next scheduled check.
