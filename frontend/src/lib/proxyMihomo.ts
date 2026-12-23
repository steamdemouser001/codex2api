export type ProxySourceKind = 'manual' | 'mihomo'

export interface ProxySourceLike {
  source?: string | null
  provider?: string | null
  node_type?: string | null
  node_key?: string | null
}

export interface ProxyQueryLike extends ProxySourceLike {
  url?: string | null
  label?: string | null
  test_ip?: string | null
  test_location?: string | null
}

export interface MihomoStatusLike {
  configured?: boolean
  reachable?: boolean
}

export type MihomoConnectionState =
  | 'checking'
  | 'unconfigured'
  | 'unreachable'
  | 'connected'

/** Missing or unknown source values are treated as legacy manual proxies. */
export function proxySourceKind(
  proxy: ProxySourceLike | null | undefined,
): ProxySourceKind {
  return proxy?.source === 'mihomo' ? 'mihomo' : 'manual'
}

export function isMihomoProxy(
  proxy: ProxySourceLike | null | undefined,
): boolean {
  return proxySourceKind(proxy) === 'mihomo'
}

/** mihomo nodes are managed by background sync and cannot be deleted here. */
export function isProxyDeletable(
  proxy: ProxySourceLike | null | undefined,
): boolean {
  return !isMihomoProxy(proxy)
}

/** Only manual proxies expose URL/label editing in the page. */
export function isProxyUrlEditable(
  proxy: ProxySourceLike | null | undefined,
): boolean {
  return !isMihomoProxy(proxy)
}

/**
 * Filter a selection down to IDs that can actually be deleted.
 * mihomo IDs are always excluded even if a stale selection contains them.
 */
export function deletableProxyIDs<T extends { id: number } & ProxySourceLike>(
  proxies: readonly T[],
  selected: Iterable<number>,
): number[] {
  const deletable = new Set<number>()
  for (const proxy of proxies) {
    if (isProxyDeletable(proxy)) deletable.add(proxy.id)
  }
  const ids: number[] = []
  for (const id of selected) {
    if (deletable.has(id)) ids.push(id)
  }
  return ids
}

/** Only manual error proxies are eligible for the page's "clear errors" bulk delete. */
export function cleanableErrorProxyCount(
  proxies: readonly ({ test_status?: string | null } & ProxySourceLike)[],
): number {
  return proxies.filter(
    (proxy) => isProxyDeletable(proxy) && proxy.test_status === 'error',
  ).length
}

export function proxyMatchesQuery(
  proxy: ProxyQueryLike | null | undefined,
  query: string,
): boolean {
  const q = query.trim().toLowerCase()
  if (!q) return true
  if (!proxy) return false
  const fields = [
    proxy.url,
    proxy.label,
    proxy.test_ip,
    proxy.test_location,
    proxy.provider,
    proxy.node_type,
    proxy.node_key,
    proxySourceKind(proxy),
  ]
  return fields.some((field) => (field ?? '').toLowerCase().includes(q))
}

export const MIHOMO_STATUS_POLL_INTERVAL_MS = 15_000

/** Only poll mihomo status while the page is visible. */
export function shouldPollMihomoStatus(
  visibilityState: string | null | undefined,
): boolean {
  return visibilityState === 'visible'
}

/** Polling starts only after the status has confirmed the source is configured. */
export function shouldStartMihomoPolling(
  visibilityState: string | null | undefined,
  configured: boolean | null | undefined,
): boolean {
  return configured === true && shouldPollMihomoStatus(visibilityState)
}

export interface MihomoNodeCountsLike {
  node_count?: number | null
  skipped?: number | null
}

/** True when a polled status shows the background sync changed the node set. */
export function mihomoNodeCountsChanged(
  previous: MihomoNodeCountsLike | null | undefined,
  next: MihomoNodeCountsLike | null | undefined,
): boolean {
  if (!previous || !next) return false
  return (
    (previous.node_count ?? 0) !== (next.node_count ?? 0) ||
    (previous.skipped ?? 0) !== (next.skipped ?? 0)
  )
}

export type ProxyEmptyView = 'list' | 'empty' | 'no-match'

export function resolveProxyEmptyView(
  totalCount: number,
  filteredCount: number,
): ProxyEmptyView {
  if (filteredCount > 0) return 'list'
  return totalCount > 0 ? 'no-match' : 'empty'
}

export function mihomoConnectionState(
  status: MihomoStatusLike | null | undefined,
): MihomoConnectionState {
  if (!status) return 'checking'
  if (!status.configured) return 'unconfigured'
  return status.reachable ? 'connected' : 'unreachable'
}

/** Sync is allowed unless the backend explicitly reports the source is unconfigured. */
export function canTriggerMihomoSync(
  status: MihomoStatusLike | null | undefined,
): boolean {
  return status?.configured !== false
}
