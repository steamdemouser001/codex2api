import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import {
  MIHOMO_STATUS_POLL_INTERVAL_MS,
  canTriggerMihomoSync,
  cleanableErrorProxyCount,
  deletableProxyIDs,
  isMihomoProxy,
  isProxyDeletable,
  isProxyUrlEditable,
  mihomoConnectionState,
  mihomoNodeCountsChanged,
  proxyMatchesQuery,
  proxySourceKind,
  resolveProxyEmptyView,
  shouldPollMihomoStatus,
  shouldStartMihomoPolling,
} from './proxyMihomo.ts'

const proxies = readFileSync(new URL('../pages/Proxies.tsx', import.meta.url), 'utf8')
const api = readFileSync(new URL('../api.ts', import.meta.url), 'utf8')

test('source defaults to manual and mihomo rows are protected from delete/edit', () => {
  assert.equal(proxySourceKind(undefined), 'manual')
  assert.equal(proxySourceKind({}), 'manual')
  assert.equal(proxySourceKind({ source: 'manual' }), 'manual')
  assert.equal(proxySourceKind({ source: 'other' }), 'manual')
  assert.equal(proxySourceKind({ source: 'mihomo' }), 'mihomo')
  assert.equal(isMihomoProxy({ source: 'mihomo' }), true)
  assert.equal(isMihomoProxy({ source: 'manual' }), false)
  assert.equal(isProxyDeletable({ source: 'mihomo' }), false)
  assert.equal(isProxyDeletable({}), true)
  assert.equal(isProxyUrlEditable({ source: 'mihomo' }), false)
  assert.equal(isProxyUrlEditable({ source: 'manual' }), true)
})

test('batch deletion filters out mihomo rows even from stale selections', () => {
  const rows = [
    { id: 1, source: 'manual' },
    { id: 2, source: 'mihomo' },
    { id: 3 },
    { id: 4, source: 'mihomo' },
  ]
  assert.deepEqual(deletableProxyIDs(rows, [1, 2, 3, 4, 99]), [1, 3])
  assert.deepEqual(deletableProxyIDs(rows, []), [])
})

test('clear-error bulk delete only counts manual error proxies', () => {
  const rows = [
    { id: 1, source: 'manual', test_status: 'error' },
    { id: 2, source: 'mihomo', test_status: 'error' },
    { id: 3, test_status: 'error' },
    { id: 4, source: 'manual', test_status: 'success' },
    { id: 5, source: 'mihomo', test_status: 'error' },
  ]
  assert.equal(cleanableErrorProxyCount(rows), 2)
  assert.equal(cleanableErrorProxyCount([]), 0)
})

test('search also matches provider, node type and node key', () => {
  const row = {
    source: 'mihomo',
    url: 'http://mihomo:18101',
    label: 'JP-Tokyo-01',
    provider: 'AirportA',
    node_type: 'shadowsocks',
    node_key: 'jp-tokyo-ss-01',
  }
  assert.equal(proxyMatchesQuery(row, 'tokyo'), true)
  assert.equal(proxyMatchesQuery(row, 'airporta'), true)
  assert.equal(proxyMatchesQuery(row, 'SHADOWSOCKS'), true)
  assert.equal(proxyMatchesQuery(row, 'ss-01'), true)
  assert.equal(proxyMatchesQuery(row, 'mihomo'), true)
  assert.equal(proxyMatchesQuery(row, 'missing'), false)
  assert.equal(proxyMatchesQuery(row, '   '), true)
  assert.equal(proxyMatchesQuery(row, 'manual'), false)
  assert.equal(proxyMatchesQuery({ url: 'socks5://1.2.3.4:1080', label: 'US' }, 'us'), true)
})

test('mihomo connection state reflects configured/reachable flags', () => {
  assert.equal(mihomoConnectionState(null), 'checking')
  assert.equal(mihomoConnectionState({ configured: false, reachable: false }), 'unconfigured')
  assert.equal(mihomoConnectionState({ configured: true, reachable: false }), 'unreachable')
  assert.equal(mihomoConnectionState({ configured: true, reachable: true }), 'connected')
  assert.equal(canTriggerMihomoSync(null), true)
  assert.equal(canTriggerMihomoSync({ configured: false }), false)
  assert.equal(canTriggerMihomoSync({ configured: true }), true)
})

test('mihomo status polling only runs while visible and configured', () => {
  assert.equal(MIHOMO_STATUS_POLL_INTERVAL_MS, 15000)
  assert.equal(shouldPollMihomoStatus('visible'), true)
  assert.equal(shouldPollMihomoStatus('hidden'), false)
  assert.equal(shouldPollMihomoStatus(undefined), false)
  assert.equal(shouldStartMihomoPolling('visible', true), true)
  assert.equal(shouldStartMihomoPolling('visible', false), false)
  assert.equal(shouldStartMihomoPolling('visible', undefined), false)
  assert.equal(shouldStartMihomoPolling('hidden', true), false)
})

test('node count or skipped changes trigger one proxy list refresh', () => {
  assert.equal(mihomoNodeCountsChanged(null, { node_count: 98, skipped: 0 }), false)
  assert.equal(mihomoNodeCountsChanged({ node_count: 98, skipped: 0 }, null), false)
  assert.equal(mihomoNodeCountsChanged({ node_count: 98, skipped: 0 }, { node_count: 98, skipped: 0 }), false)
  assert.equal(mihomoNodeCountsChanged({ node_count: 98 }, { node_count: 98, skipped: 0 }), false)
  assert.equal(mihomoNodeCountsChanged({ node_count: 98, skipped: 0 }, { node_count: 99, skipped: 0 }), true)
  assert.equal(mihomoNodeCountsChanged({ node_count: 98, skipped: 0 }, { node_count: 98, skipped: 2 }), true)
})

test('empty state distinguishes no proxies from no matching results', () => {
  assert.equal(resolveProxyEmptyView(0, 0), 'empty')
  assert.equal(resolveProxyEmptyView(12, 0), 'no-match')
  assert.equal(resolveProxyEmptyView(12, 3), 'list')
  assert.equal(resolveProxyEmptyView(0, 1), 'list')
})

test('API exposes mihomo status/sync and ProxyRow source fields', () => {
  assert.match(api, /getMihomoStatus:\s*\(\)\s*=>\s*\n\s*request<MihomoStatus>\('\/mihomo\/status'\)/)
  assert.match(api, /syncMihomo:\s*\(\)\s*=>\s*\n\s*request<MihomoSyncResult>\('\/mihomo\/sync', \{ method: 'POST' \}\)/)
  assert.match(api, /export interface ProxyRow[\s\S]*source\?: 'manual' \| 'mihomo'/)
  assert.match(api, /node_key\?: string/)
  assert.match(api, /provider\?: string/)
  assert.match(api, /node_type\?: string/)
  assert.match(api, /export interface MihomoStatus[\s\S]*?skipped\?: number/)
  assert.match(api, /export interface MihomoStatus/)
  assert.match(api, /export interface MihomoSyncResult/)
})

test('Proxy page wires mihomo panel, sync flow and hides manual add entry', () => {
  assert.match(proxies, /api\.getMihomoStatus\(\)/)
  assert.match(proxies, /api\.syncMihomo\(\)/)
  assert.match(proxies, /refreshMihomoStatus\(\)/)
  assert.match(proxies, /proxies\.mihomoSourceTitle/)
  assert.match(proxies, /proxies\.mihomoStatusConfigured/)
  assert.match(proxies, /proxies\.mihomoStatusNotConfigured/)
  assert.match(proxies, /proxies\.mihomoStatusReachable/)
  assert.match(proxies, /proxies\.mihomoStatusUnreachable/)
  assert.match(proxies, /proxies\.mihomoLastError/)
  assert.match(proxies, /proxies\.mihomoSyncNow/)
  assert.match(proxies, /proxies\.mihomoSyncing/)
  assert.match(proxies, /proxies\.mihomoSyncFailed/)
  assert.match(proxies, /proxies\.mihomoSkippedNodes/)
  assert.match(proxies, /mihomoStatus\.skipped/)
  assert.match(proxies, /mihomoStatusError/)
  assert.match(proxies, /proxies\.mihomoStatusFetchFailed/)
  assert.match(proxies, /proxies\.mihomoStatusFetchFailedDetail/)
  assert.match(proxies, /setMihomoStatusError\(getErrorMessage\(error\)\)/)
  assert.match(proxies, /MIHOMO_STATUS_POLL_INTERVAL_MS/)
  assert.match(proxies, /shouldStartMihomoPolling\(document\.visibilityState, mihomoConfigured\)/)
  assert.match(proxies, /mihomoNodeCountsChanged\(previous, next\)/)
  assert.match(proxies, /mihomoStatusRef\.current = mihomoRes\.status/)
  assert.match(proxies, /mihomoStatusRef\.current = result\.status/)
  assert.match(proxies, /refreshMihomoStatus\(true\)/)
  assert.match(proxies, /\[mihomoConfigured, refreshMihomoStatus\]/)
  assert.match(proxies, /document\.addEventListener\("visibilitychange"/)
  assert.match(proxies, /document\.removeEventListener\("visibilitychange"/)
  assert.match(proxies, /window\.clearInterval\(timer\)/)
  assert.match(proxies, /proxies\.mihomoManagedHint/)
  assert.match(proxies, /ProxySourceBadges/)
  assert.match(proxies, /proxy\.provider/)
  assert.match(proxies, /proxy\.node_type/)
  assert.match(proxies, /deletableProxyIDs\(proxies, selected\)/)
  assert.match(proxies, /cleanableErrorProxyCount\(proxies\)/)
  assert.match(proxies, /resolveProxyEmptyView\(proxies\.length, filteredProxies\.length\)/)
  assert.match(proxies, /proxies\.noMatchProxies/)
  assert.match(proxies, /proxies\.noMatchProxiesDesc/)
  assert.match(proxies, /proxies\.noEnabledProxyHint/)
  assert.match(proxies, /noProxiesHint/)
  assert.match(proxies, /poolUnavailableHint/)
  assert.match(proxies, /isMihomoProxy\(p\)/)
  assert.match(proxies, /isProxyDeletable/)
  assert.match(proxies, /disabled[\s\S]{0,400}proxies\.mihomoManagedHint/)
  assert.doesNotMatch(proxies, /handleAdd\b/)
  assert.doesNotMatch(proxies, /setShowAdd\b/)
  assert.doesNotMatch(proxies, /api\.addProxies\(/)
  assert.doesNotMatch(proxies, /t\("proxies\.addProxy"\)/)
  assert.doesNotMatch(proxies, /t\("proxies\.addProxyTitle"\)/)
  assert.doesNotMatch(proxies, /t\("proxies\.insertTemplate"\)/)
})
