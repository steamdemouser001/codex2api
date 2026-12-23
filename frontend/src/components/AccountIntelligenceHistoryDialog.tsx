import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import type { TFunction } from 'i18next'
import {
  AlertTriangle,
  Check,
  Clock3,
  Copy,
  ExternalLink,
  History,
  RefreshCw,
} from 'lucide-react'
import { api } from '../api'
import { refreshIntelligenceBars } from '../hooks/useIntelligenceBars'
import {
  formatConfidence,
  formatIntelligenceDurationMs,
  intelligenceColor,
  intelligenceDecisionLabel,
  intelligenceRunDecision,
  intelligenceRunFamilyName,
  intelligenceRunOutput,
  intelligenceRunProbability,
  intelligenceRunPredictionID,
  intelligenceRunPredictionName,
  intelligenceRunThreshold,
  intelligenceScheduleLabel,
  intelligenceStatusLabel,
  type IntelligenceBar,
  type IntelligencePage,
  type IntelligenceRun,
  type IntelligenceStatus,
} from '../lib/intelligenceCheck'
import { getErrorMessage } from '../utils/error'
import { cn } from '../lib/utils'
import { Button } from './ui/button'
import { Switch } from './ui/switch'
import { ValuePill, type ValuePillTone } from './ui/beautiful'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from './ui/dialog'
import IntelligenceRunDialog from './IntelligenceRunDialog'
import {
  IntelligenceAnalysisDetails,
  IntelligenceSamplesDetails,
  ThresholdBadge,
} from './IntelligenceFingerprintDetails'

function verdict(run: IntelligenceRun, t: TFunction) {
  if (run.status === 'queued' || run.status === 'running') return intelligenceStatusLabel(run.status, t)
  if (run.status === 'error') return t('intelligenceCheck.historyDialog.verdictError')
  if (run.status === 'interrupted') return t('intelligenceCheck.historyDialog.verdictInterrupted')
  const decision = intelligenceRunDecision(run)
  const probability = intelligenceRunProbability(run)
  const threshold = intelligenceRunThreshold(run)
  if (decision === 'scored') {
    if (probability === null) return t('intelligenceCheck.historyDialog.verdictConfidenceUnavailable')
    const passed = probability >= threshold
    return t(
      passed
        ? 'intelligenceCheck.historyDialog.verdictConfidencePass'
        : 'intelligenceCheck.historyDialog.verdictConfidenceFail',
      {
        confidence: formatConfidence(probability),
        threshold: formatConfidence(threshold),
      },
    )
  }
  if (decision) {
    return t('intelligenceCheck.historyDialog.verdictDecision', {
      decision: intelligenceDecisionLabel(decision, t),
    })
  }
  return t('intelligenceCheck.historyDialog.verdictConfidenceUnavailable')
}

function statusTone(status: IntelligenceStatus): ValuePillTone {
  switch (status) {
    case 'normal':
      return 'success'
    case 'degraded':
    case 'error':
      return 'danger'
    case 'running':
      return 'primary'
    case 'queued':
      return 'info'
    default:
      return 'neutral'
  }
}

function statusBorderClass(status: IntelligenceStatus): string {
  switch (status) {
    case 'normal':
      return 'border-l-emerald-500'
    case 'degraded':
      return 'border-l-red-500'
    case 'error':
      return 'border-l-red-800 dark:border-l-red-600'
    case 'running':
    case 'queued':
      return 'border-l-primary'
    default:
      return 'border-l-muted-foreground/40'
  }
}

function CopyOutputButton({ text, t }: { text: string; t: TFunction }) {
  const [copied, setCopied] = useState(false)
  if (!text) return null
  const onCopy = async () => {
    try {
      await navigator.clipboard?.writeText(text)
      setCopied(true)
      window.setTimeout(() => setCopied(false), 1500)
    } catch {
      // ignore
    }
  }
  return (
    <button
      type="button"
      onClick={() => void onCopy()}
      className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
      aria-label={t('intelligenceCheck.historyDialog.copyOutputAria')}
    >
      {copied ? (
        <>
          <Check className="size-3 text-emerald-500" />
          <span className="text-emerald-600 dark:text-emerald-400">{t('intelligenceCheck.historyDialog.copied')}</span>
        </>
      ) : (
        <>
          <Copy className="size-3" />
          <span>{t('intelligenceCheck.historyDialog.copy')}</span>
        </>
      )}
    </button>
  )
}

export default function AccountIntelligenceHistoryDialog({
  accountID,
  accountName,
  onClose,
}: {
  accountID: number | null
  accountName?: string
  onClose: () => void
}) {
  const { t, i18n } = useTranslation()
  const locale = i18n.language || undefined
  const [page, setPage] = useState(1)
  const [data, setData] = useState<IntelligencePage<IntelligenceRun> | null>(null)
  const [enabled, setEnabled] = useState<boolean | null>(null)
  const [error, setError] = useState('')
  const [schedule, setSchedule] = useState<IntelligenceBar | null>(null)
  const [saving, setSaving] = useState(false)
  const [refreshing, setRefreshing] = useState(false)
  const [detailRunID, setDetailRunID] = useState<number | null>(null)
  const changing = useRef(false)
  const [refresh, setRefresh] = useState(0)

  useEffect(() => {
    setPage(1)
    setEnabled(null)
    setSchedule(null)
    setDetailRunID(null)
  }, [accountID])

  useEffect(() => {
    setData(null)
    setError('')
    if (!accountID) return
    const controller = new AbortController()
    let timer: ReturnType<typeof setTimeout> | undefined
    const load = async () => {
      if (document.hidden) {
        timer = setTimeout(load, 4000)
        return
      }
      try {
        const [runs, bars] = await Promise.all([
          api.getIntelligenceRuns(page, { account_id: accountID }, controller.signal),
          api.getIntelligenceBars([accountID], controller.signal),
        ])
        if (controller.signal.aborted) return
        setData(runs)
        setSchedule(bars.bars[String(accountID)] ?? null)
        if (!changing.current) setEnabled(bars.bars[String(accountID)]?.enabled ?? false)
        setError('')
      } catch (e) {
        if (!controller.signal.aborted) setError(getErrorMessage(e))
      } finally {
        if (!controller.signal.aborted) {
          setRefreshing(false)
          timer = setTimeout(load, 4000)
        }
      }
    }
    void load()
    return () => {
      controller.abort()
      clearTimeout(timer)
    }
  }, [accountID, page, refresh])

  const toggle = async (value: boolean) => {
    if (!accountID) return
    changing.current = true
    setSaving(true)
    try {
      await api.setIntelligenceAccounts([accountID], value)
      setEnabled(value)
      setError('')
      refreshIntelligenceBars()
    } catch (e) {
      setError(getErrorMessage(e))
    } finally {
      changing.current = false
      setSaving(false)
    }
  }

  const scheduleText = schedule ? intelligenceScheduleLabel(schedule, t, locale) : ''
  const totalPages = data ? Math.max(1, Math.ceil(data.total / Math.max(1, data.page_size))) : 1
  const resolvedName = accountName || data?.items[0]?.account_name || `#${accountID}`

  return (
    <>
      <Dialog open={!!accountID} onOpenChange={(open) => { if (!open) onClose() }}>
        <DialogContent className="sm:max-w-3xl">
          <DialogHeader>
            <DialogTitle className="flex items-center gap-2 break-words [overflow-wrap:anywhere] pr-6">
              <span className="flex size-7 shrink-0 items-center justify-center rounded-lg border border-primary/20 bg-primary/10 text-primary">
                <History className="size-3.5" />
              </span>
              <span className="min-w-0">
                {t('intelligenceCheck.historyDialog.title', { name: resolvedName })}
              </span>
            </DialogTitle>
            <DialogDescription>
              {t('intelligenceCheck.historyDialog.description')}
            </DialogDescription>
          </DialogHeader>

          {/* Control Strip */}
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-border/80 bg-muted/30 px-3.5 py-2.5 text-sm">
            <label className="flex items-center gap-2.5 font-medium text-foreground">
              <span>{t('intelligenceCheck.historyDialog.autoToggle')}</span>
              <Switch
                aria-label={t('intelligenceCheck.historyDialog.autoToggle')}
                checked={enabled ?? false}
                disabled={enabled === null || saving}
                onCheckedChange={(v) => void toggle(v)}
              />
            </label>
            <div className="flex flex-wrap items-center gap-2">
              {scheduleText && (
                <span className="inline-flex items-center gap-1.5 rounded-full border border-border/75 bg-card px-2.5 py-1 text-xs text-muted-foreground">
                  <Clock3 className="size-3 shrink-0 text-primary" />
                  <span>{scheduleText}</span>
                </span>
              )}
              <Button
                type="button"
                variant="outline"
                size="sm"
                onClick={() => {
                  setRefreshing(true)
                  setRefresh((n) => n + 1)
                }}
              >
                <RefreshCw className={cn('size-3.5', refreshing && 'animate-spin')} />
                {t('intelligenceCheck.historyDialog.refresh')}
              </Button>
            </div>
          </div>

          {error && (
            <div
              role="alert"
              className="flex items-center gap-2 rounded-xl border border-destructive/40 bg-destructive/8 px-3.5 py-2.5 text-sm text-destructive"
            >
              <AlertTriangle className="size-4 shrink-0" />
              <span>{error}</span>
            </div>
          )}

          {!data && !error && (
            <p className="py-10 text-center text-sm text-muted-foreground">
              {t('intelligenceCheck.historyDialog.loading')}
            </p>
          )}

          {data?.items.length === 0 && (
            <div className="rounded-xl border border-dashed border-border bg-muted/20 px-4 py-10 text-center text-sm text-muted-foreground">
              {t('intelligenceCheck.historyDialog.empty')}
            </div>
          )}

          <div className="min-w-0 space-y-3">
            {data?.items
              .slice()
              .sort((a, b) => b.id - a.id)
              .map((run) => {
                const durationMs = run.duration_ms ?? 0
                const probability = intelligenceRunProbability(run)
                const threshold = intelligenceRunThreshold(run)
                const decision = intelligenceRunDecision(run)
                const predictionName = intelligenceRunPredictionName(run)
                const predictionID = intelligenceRunPredictionID(run)
                const familyName = intelligenceRunFamilyName(run)
                const outputText = intelligenceRunOutput(run)
                const tokenValues = [
                  run.input_tokens ?? 0,
                  run.output_tokens ?? 0,
                  run.reasoning_tokens ?? 0,
                ]
                const cachedTokens = run.cached_tokens ?? 0
                const hasTokens =
                  tokenValues.some((value) => value > 0) || cachedTokens > 0

                return (
                  <article
                    key={run.id}
                    className={cn(
                      'min-w-0 space-y-3 rounded-xl border border-border/80 border-l-[3px] bg-card p-4 text-sm shadow-2xs transition-colors',
                      statusBorderClass(run.status),
                    )}
                  >
                    <div className="flex flex-wrap items-center gap-2">
                      <ValuePill tone={statusTone(run.status)}>
                        <span
                          className="size-1.5 rounded-full bg-current"
                          style={{ backgroundColor: intelligenceColor(run.status) }}
                        />
                        {intelligenceStatusLabel(run.status, t)}
                      </ValuePill>
                      <span className="rounded-md bg-muted/70 px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground">
                        {run.source === 'manual'
                          ? t('intelligenceCheck.historyDialog.sourceManual')
                          : t('intelligenceCheck.historyDialog.sourceAutomatic')}
                      </span>
                      <time className="text-xs tabular-nums text-muted-foreground">
                        {new Date(run.created_at || 0).toLocaleString(locale)}
                      </time>
                      <div className="ml-auto flex items-center gap-1.5">
                        <span className="rounded-md border border-border/70 bg-muted/40 px-1.5 py-0.5 font-mono text-[11px] tabular-nums text-muted-foreground">
                          #{run.id}
                        </span>
                        <Button
                          type="button"
                          variant="ghost"
                          size="xs"
                          onClick={() => setDetailRunID(run.id)}
                          className="text-muted-foreground hover:text-foreground"
                        >
                          <ExternalLink className="size-3" />
                          {t('intelligenceCheck.historyDialog.details')}
                        </Button>
                      </div>
                    </div>

                    <div className="grid gap-2 rounded-lg border border-border/65 bg-muted/25 px-3 py-2 text-xs sm:grid-cols-2">
                      <div className="min-w-0 space-y-1.5">
                        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground">
                          <span className="break-all">
                            {t('intelligenceCheck.historyDialog.predictionLabel')}
                            <strong className="font-medium text-foreground">
                              {predictionName || '—'}
                            </strong>
                            {predictionID && predictionID !== predictionName ? (
                              <span className="ml-1.5 font-mono text-[11px]">
                                {predictionID}
                              </span>
                            ) : null}
                          </span>
                          {familyName && (
                            <span className="break-all">
                              {t('intelligenceCheck.historyDialog.familyLabel')}
                              <strong className="font-medium text-foreground">
                                {familyName}
                              </strong>
                            </span>
                          )}
                        </div>
                        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted-foreground">
                          <span className="break-all font-mono">
                            {t('intelligenceCheck.historyDialog.modelLabel')}
                            {run.model}
                            {run.reasoning_effort ? ` · ${run.reasoning_effort}` : ''}
                          </span>
                          {run.response_model && (
                            <span className="break-all font-mono">
                              {t('intelligenceCheck.historyDialog.responseModelLabel')}
                              {run.response_model}
                            </span>
                          )}
                        </div>
                      </div>
                      <div className="flex min-w-0 flex-col justify-center gap-1.5">
                        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px]">
                          <span className="inline-flex items-center gap-1.5 text-muted-foreground">
                            {t('intelligenceCheck.historyDialog.confidenceLabel')}
                            <strong className="font-mono text-xs font-medium text-foreground">
                              {formatConfidence(probability)}
                            </strong>
                          </span>
                          <ThresholdBadge
                            probability={probability}
                            threshold={threshold}
                            t={t}
                          />
                          <span className="text-muted-foreground">
                            {t('intelligenceCheck.historyDialog.decisionLabel')}
                            <strong className="font-medium text-foreground">
                              {intelligenceDecisionLabel(decision, t)}
                            </strong>
                          </span>
                        </div>
                        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px] text-muted-foreground">
                          <span className="tabular-nums">
                            {t('intelligenceCheck.historyDialog.durationText', {
                              duration: formatIntelligenceDurationMs(durationMs, t),
                            })}
                          </span>
                          {hasTokens && (
                            <span className="tabular-nums">
                              {t('intelligenceCheck.historyDialog.tokensLabel')}
                              {tokenValues.join(' / ')}
                              {cachedTokens ? ` / ${cachedTokens}` : ''}
                            </span>
                          )}
                        </div>
                      </div>
                    </div>

                    <div className="flex flex-wrap items-baseline gap-x-5 gap-y-1.5 text-xs">
                      <p className="break-words text-foreground">
                        {t('intelligenceCheck.historyDialog.verdictPrefix')}
                        <span className="font-medium">{verdict(run, t)}</span>
                      </p>
                    </div>

                    <IntelligenceSamplesDetails run={run} t={t} compact />
                    <IntelligenceAnalysisDetails run={run} t={t} compact />

                    <div>
                      <div className="mb-1 flex items-center justify-between gap-2">
                        <p className="text-xs font-medium text-muted-foreground">
                          {t('intelligenceCheck.historyDialog.actualOutput')}
                        </p>
                        <CopyOutputButton text={outputText} t={t} />
                      </div>
                      <pre className="max-h-48 overflow-auto overscroll-contain whitespace-pre-wrap break-words rounded-lg border border-border/65 bg-muted/35 p-3 font-sans text-sm [overflow-wrap:anywhere]">
                        {outputText || t('intelligenceCheck.historyDialog.noOutput')}
                      </pre>
                    </div>

                    {run.error && (
                      <div>
                        <p className="mb-1 text-xs font-medium text-destructive">
                          {t('intelligenceCheck.historyDialog.errorLabel')}
                        </p>
                        <pre className="max-h-48 overflow-auto overscroll-contain whitespace-pre-wrap break-words rounded-lg border border-destructive/30 bg-destructive/[0.06] p-3 font-sans text-sm text-red-800 dark:text-red-300 [overflow-wrap:anywhere]">
                          {run.error}
                        </pre>
                      </div>
                    )}

                    {run.action_message && (
                      <p className="break-words rounded-lg bg-amber-500/8 px-2.5 py-1.5 text-xs text-amber-800 dark:text-amber-300">
                        {run.action_message}
                      </p>
                    )}
                  </article>
                )
              })}
          </div>

          {data && (
            <div className="flex flex-wrap items-center justify-between gap-2 border-t pt-4 text-xs text-muted-foreground">
              <span className="tabular-nums">
                {t('intelligenceCheck.historyDialog.pagination', {
                  total: data.total,
                  page,
                  totalPages,
                })}
              </span>
              <div className="flex gap-2">
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={page <= 1}
                  onClick={() => setPage((p) => p - 1)}
                >
                  {t('intelligenceCheck.historyDialog.prevPage')}
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  disabled={page * data.page_size >= data.total}
                  onClick={() => setPage((p) => p + 1)}
                >
                  {t('intelligenceCheck.historyDialog.nextPage')}
                </Button>
              </div>
            </div>
          )}
        </DialogContent>
      </Dialog>

      <IntelligenceRunDialog
        id={detailRunID}
        onClose={() => setDetailRunID(null)}
      />
    </>
  )
}
