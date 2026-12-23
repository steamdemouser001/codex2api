import { useState, type ReactNode } from "react";
import type { TFunction } from "i18next";
import { Check, ChevronRight, Copy } from "lucide-react";
import {
  confidenceMeetsThreshold,
  formatConfidence,
  formatIntelligenceDurationMs,
  intelligenceDecisionLabel,
  intelligenceRunDecision,
  intelligenceRunFamilyName,
  intelligenceRunPredictionID,
  intelligenceRunPredictionName,
  intelligenceRunProbability,
  intelligenceRunThreshold,
  intelligenceSampleStateLabel,
  type DubiasAnalysis,
  type DubiasCalibration,
  type DubiasSample,
  type IntelligenceRun,
} from "../lib/intelligenceCheck";
import { cn } from "../lib/utils";

const MAX_COMPACT_RESULTS = 5;

export function sampleStateTone(state: string): string {
  switch (state) {
    case "complete":
      return "border-emerald-500/25 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300";
    case "invalid":
      return "border-amber-500/25 bg-amber-500/10 text-amber-700 dark:text-amber-300";
    case "error":
    case "interrupted":
    case "cancelled":
      return "border-destructive/25 bg-destructive/10 text-destructive dark:text-red-300";
    case "queued":
    case "waiting":
    case "streaming":
      return "border-sky-500/25 bg-sky-500/10 text-sky-700 dark:text-sky-300";
    default:
      return "border-border/70 bg-muted/50 text-muted-foreground";
  }
}

function CopyButton({
  text,
  label,
  t,
}: {
  text: string;
  label: string;
  t: TFunction;
}) {
  const [copied, setCopied] = useState(false);
  if (!text) return null;
  const copy = async () => {
    try {
      await navigator.clipboard?.writeText(text);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    } catch {
      // Clipboard may be unavailable; keep the button inert.
    }
  };
  return (
    <button
      type="button"
      onClick={(event) => {
        event.preventDefault();
        event.stopPropagation();
        void copy();
      }}
      aria-label={label}
      className="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[11px] font-medium text-muted-foreground transition-colors hover:bg-muted hover:text-foreground"
    >
      {copied ? (
        <>
          <Check className="size-3 text-emerald-500" />
          <span className="text-emerald-600 dark:text-emerald-400">
            {t("intelligenceCheck.historyDialog.copied")}
          </span>
        </>
      ) : (
        <>
          <Copy className="size-3" />
          <span>{t("intelligenceCheck.historyDialog.copy")}</span>
        </>
      )}
    </button>
  );
}

export function ThresholdBadge({
  probability,
  threshold,
  t,
}: {
  probability?: number | null;
  threshold: number;
  t: TFunction;
}) {
  const met = confidenceMeetsThreshold(probability, threshold);
  return (
    <span
      className={cn(
        "inline-flex items-center rounded-full border px-2 py-0.5 text-[11px] font-medium tabular-nums",
        met === null
          ? "border-border/70 bg-muted/40 text-muted-foreground"
          : met
            ? "border-emerald-500/25 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
            : "border-red-500/25 bg-red-500/10 text-red-700 dark:text-red-300",
      )}
    >
      {met === null
        ? t("intelligenceCheck.threshold.unavailable")
        : t(
            met
              ? "intelligenceCheck.threshold.met"
              : "intelligenceCheck.threshold.missed",
            { threshold: formatConfidence(threshold) },
          )}
    </span>
  );
}

function Metric({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="min-w-0 rounded-lg border border-border/65 bg-muted/20 px-2.5 py-1.5">
      <dt className="text-[10px] text-muted-foreground">{label}</dt>
      <dd className="mt-0.5 break-all font-mono text-[11px] font-medium tabular-nums text-foreground">
        {children}
      </dd>
    </div>
  );
}

function BooleanText({ value, t }: { value: boolean; t: TFunction }) {
  return (
    <>
      {value
        ? t("intelligenceCheck.analysis.yes")
        : t("intelligenceCheck.analysis.no")}
    </>
  );
}

function CalibrationContent({
  calibration,
  t,
}: {
  calibration: DubiasCalibration;
  t: TFunction;
}) {
  return (
    <dl className="grid gap-2 sm:grid-cols-2">
      <Metric label={t("intelligenceCheck.analysis.calibrationMethod")}>
        {calibration.method || "—"}
      </Metric>
      <Metric label={t("intelligenceCheck.analysis.calibrationRun")}>
        {calibration.run || "—"}
      </Metric>
      <Metric label={t("intelligenceCheck.analysis.calibrationTau")}>
        {Number.isFinite(calibration.tau) ? calibration.tau : "—"}
      </Metric>
      <Metric label={t("intelligenceCheck.analysis.calibrationSHA")}>
        {calibration.sha256 || "—"}
      </Metric>
    </dl>
  );
}

function AnalysisResults({
  analysis,
  compact,
  t,
}: {
  analysis: DubiasAnalysis;
  compact: boolean;
  t: TFunction;
}) {
  const results = Array.isArray(analysis.results) ? analysis.results : [];
  if (results.length === 0) {
    return (
      <p className="rounded-lg border border-dashed border-border/70 bg-muted/20 px-3 py-2 text-xs text-muted-foreground">
        {t("intelligenceCheck.analysis.resultsEmpty")}
      </p>
    );
  }
  const visible = compact ? results.slice(0, MAX_COMPACT_RESULTS) : results;
  return (
    <div className="space-y-1">
      <div className="hidden grid-cols-[1.5rem_minmax(0,1fr)_4rem_4.5rem] gap-2 px-2 text-[10px] text-muted-foreground sm:grid">
        <span>{t("intelligenceCheck.analysis.rank")}</span>
        <span>{t("intelligenceCheck.analysis.candidate")}</span>
        <span className="text-right">
          {t("intelligenceCheck.analysis.candidateProbability")}
        </span>
        <span className="text-right">
          {t("intelligenceCheck.analysis.candidateScore")}
        </span>
      </div>
      {visible.map((result, index) => (
        <div
          key={`${result.model}-${index}`}
          className={cn(
            "grid grid-cols-[1.5rem_minmax(0,1fr)_4rem_4.5rem] items-center gap-2 rounded-lg px-2 py-1.5 text-xs",
            index === 0 && "bg-primary/[0.06]",
          )}
        >
          <span
            className={cn(
              "text-center text-[11px] tabular-nums",
              index === 0
                ? "font-semibold text-primary"
                : "text-muted-foreground",
            )}
          >
            {index + 1}
          </span>
          <span className="min-w-0">
            <span
              className={cn(
                "block truncate font-mono",
                index === 0 && "font-semibold",
              )}
              title={result.display_name || result.model}
            >
              {result.display_name || result.model || "—"}
            </span>
            <span className="block truncate text-[10px] text-muted-foreground">
              {[result.family_name, result.model].filter(Boolean).join(" · ")}
            </span>
          </span>
          <span className="text-right tabular-nums">
            {formatConfidence(result.probability)}
          </span>
          <span className="text-right font-mono tabular-nums text-muted-foreground">
            {Number.isFinite(result.score) ? result.score.toFixed(3) : "—"}
          </span>
        </div>
      ))}
      {compact && results.length > visible.length && (
        <p className="px-2 text-[11px] text-muted-foreground">
          {t("intelligenceCheck.analysis.resultsMore", {
            count: results.length - visible.length,
          })}
        </p>
      )}
    </div>
  );
}

function AnalysisDiagnostics({
  analysis,
  t,
}: {
  analysis: DubiasAnalysis;
  t: TFunction;
}) {
  const diagnostics = Array.isArray(analysis.diagnostics)
    ? analysis.diagnostics
    : [];
  if (diagnostics.length === 0) return null;
  return (
    <div className="space-y-1">
      {diagnostics.map((diagnostic) => (
        <div
          key={diagnostic.index}
          className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-lg border border-border/60 bg-card px-2.5 py-1.5 text-[11px]"
        >
          <span className="font-medium text-foreground">
            {t("intelligenceCheck.analysis.diagnosticIndex", {
              index: diagnostic.index + 1,
            })}
          </span>
          <span className="tabular-nums text-muted-foreground">
            {t("intelligenceCheck.analysis.diagnosticParsed", {
              parsed: diagnostic.parsed_numbers,
              minimum: diagnostic.minimum_numbers,
            })}
          </span>
          <span className="tabular-nums text-muted-foreground">
            {t("intelligenceCheck.analysis.diagnosticRawOutOfRange", {
              count: diagnostic.raw_out_of_range_count,
            })}
          </span>
          <span
            className={cn(
              "ml-auto rounded-full border px-1.5 py-0.5 text-[10px]",
              diagnostic.accepted
                ? "border-emerald-500/25 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                : "border-amber-500/25 bg-amber-500/10 text-amber-700 dark:text-amber-300",
            )}
          >
            {diagnostic.accepted
              ? t("intelligenceCheck.analysis.diagnosticAccepted")
              : t("intelligenceCheck.analysis.diagnosticRejected")}
          </span>
        </div>
      ))}
    </div>
  );
}

function AnalysisDetailBlocks({
  analysis,
  run,
  t,
}: {
  analysis: DubiasAnalysis;
  run: IntelligenceRun;
  t: TFunction;
}) {
  const sequence = analysis.sequence;
  return (
    <>
      {analysis.calibration && (
        <div className="space-y-1.5">
          <h4 className="text-xs font-semibold text-foreground">
            {t("intelligenceCheck.analysis.calibration")}
          </h4>
          <CalibrationContent calibration={analysis.calibration} t={t} />
        </div>
      )}
      {sequence && (
        <div className="space-y-1.5">
          <h4 className="text-xs font-semibold text-foreground">
            {t("intelligenceCheck.analysis.sequence")}
          </h4>
          <dl className="grid gap-2 sm:grid-cols-3">
            <Metric
              label={t("intelligenceCheck.analysis.sequenceAutocorrelation")}
            >
              {Number.isFinite(sequence.autocorrelation)
                ? sequence.autocorrelation.toFixed(4)
                : "—"}
            </Metric>
            <Metric
              label={t("intelligenceCheck.analysis.sequenceSmallStepShare")}
            >
              {Number.isFinite(sequence.small_step_share)
                ? formatConfidence(sequence.small_step_share)
                : "—"}
            </Metric>
            <Metric label={t("intelligenceCheck.analysis.sequenceModelLike")}>
              <BooleanText value={sequence.model_like} t={t} />
            </Metric>
          </dl>
        </div>
      )}
      {analysis.diagnostics?.length > 0 && (
        <div className="space-y-1.5">
          <h4 className="text-xs font-semibold text-foreground">
            {t("intelligenceCheck.analysis.diagnostics")}
          </h4>
          <AnalysisDiagnostics analysis={analysis} t={t} />
        </div>
      )}
      <dl className="grid gap-2 sm:grid-cols-2">
        <Metric label={t("intelligenceCheck.analysis.modelVersion")}>
          {analysis.model_version?.base_sha256 || "—"}
        </Metric>
        {run.detector_built_at && (
          <Metric label={t("intelligenceCheck.analysis.detectorBuiltAt")}>
            {run.detector_built_at}
          </Metric>
        )}
      </dl>
    </>
  );
}

export function IntelligenceAnalysisDetails({
  run,
  t,
  compact = false,
}: {
  run: IntelligenceRun;
  t: TFunction;
  compact?: boolean;
}) {
  const analysis = run.analysis;
  if (!analysis) return null;
  const probability = intelligenceRunProbability(run);
  const threshold = intelligenceRunThreshold(run);
  const decision = intelligenceRunDecision(run) || analysis.decision;
  const predictionName = intelligenceRunPredictionName(run);
  const predictionID = intelligenceRunPredictionID(run);
  const familyName = intelligenceRunFamilyName(run);
  const usedOutputs = Number.isFinite(analysis.used_outputs)
    ? analysis.used_outputs
    : 0;
  const evidence = analysis.evidence;

  return (
    <section className="space-y-2 rounded-xl border border-border/75 bg-card p-3.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-sm font-semibold text-foreground">
          {t("intelligenceCheck.analysis.title")}
        </h3>
        <ThresholdBadge probability={probability} threshold={threshold} t={t} />
      </div>
      <div className="space-y-3">
        <div className="flex flex-wrap items-center gap-2">
          <span className="rounded-md border border-border/70 bg-muted/40 px-2 py-0.5 text-[11px] font-medium text-foreground">
            {t("intelligenceCheck.analysis.decision")}:{" "}
            {intelligenceDecisionLabel(decision, t)}
          </span>
          <span className="inline-flex items-center gap-1.5 rounded-md border border-border/70 bg-card px-2 py-0.5 text-[11px] text-muted-foreground">
            {t("intelligenceCheck.analysis.probability")}:{" "}
            <strong className="font-mono text-foreground">
              {formatConfidence(probability)}
            </strong>
          </span>
          <span className="rounded-md border border-border/70 bg-card px-2 py-0.5 text-[11px] text-muted-foreground">
            {t("intelligenceCheck.analysis.usedOutputs")}:{" "}
            <strong className="font-mono text-foreground">{usedOutputs}</strong>
          </span>
          <span className="rounded-md border border-border/70 bg-card px-2 py-0.5 text-[11px] text-muted-foreground">
            {t("intelligenceCheck.analysis.method")}:{" "}
            <strong className="font-mono text-foreground">
              {analysis.method || "—"}
            </strong>
          </span>
        </div>

        <div className="grid gap-2 sm:grid-cols-2">
          <Metric label={t("intelligenceCheck.analysis.prediction")}>
            {predictionName || "—"}
            {predictionID && predictionID !== predictionName ? (
              <span className="block text-[10px] font-normal text-muted-foreground">
                {predictionID}
              </span>
            ) : null}
          </Metric>
          <Metric label={t("intelligenceCheck.analysis.family")}>
            {familyName || "—"}
          </Metric>
          <Metric label={t("intelligenceCheck.analysis.rankingScore")}>
            {typeof analysis.ranking_score === "number" &&
            Number.isFinite(analysis.ranking_score)
              ? analysis.ranking_score.toFixed(4)
              : "—"}
          </Metric>
          <Metric label={t("intelligenceCheck.analysis.probabilityStatus")}>
            {analysis.probability_status || "—"}
            {analysis.probability_scope
              ? ` · ${analysis.probability_scope}`
              : ""}
          </Metric>
        </div>

        {evidence && (
          <div
            className={cn(
              "rounded-lg border px-3 py-2 text-xs",
              evidence.insufficient
                ? "border-amber-500/25 bg-amber-500/8 text-amber-800 dark:text-amber-300"
                : "border-border/70 bg-muted/25 text-muted-foreground",
            )}
          >
            <div className="flex flex-wrap items-center gap-2 font-medium text-foreground">
              <span>{t("intelligenceCheck.analysis.evidence")}</span>
              <span>{evidence.label || "—"}</span>
              {evidence.insufficient && (
                <span className="rounded-full border border-amber-500/25 px-1.5 py-0.5 text-[10px]">
                  {t("intelligenceCheck.analysis.evidenceInsufficient")}
                </span>
              )}
            </div>
            {evidence.reason ? (
              <p className="mt-1 leading-relaxed">{evidence.reason}</p>
            ) : null}
            {evidence.method ? (
              <p className="mt-1 font-mono text-[10px] opacity-80">
                {t("intelligenceCheck.analysis.method")}: {evidence.method}
              </p>
            ) : null}
          </div>
        )}

        <div className="space-y-2">
          <h4 className="text-xs font-semibold text-foreground">
            {t("intelligenceCheck.analysis.results")}
          </h4>
          <AnalysisResults analysis={analysis} compact={compact} t={t} />
        </div>

        {compact ? (
          <details className="rounded-lg border border-border/70 bg-muted/20 px-3 py-2">
            <summary className="flex cursor-pointer list-none items-center gap-1.5 text-xs font-medium text-muted-foreground hover:text-foreground [&::-webkit-details-marker]:hidden">
              <ChevronRight className="size-3.5 transition-transform [[open]>&]:rotate-90" />
              <span>{t("intelligenceCheck.analysis.moreDetails")}</span>
            </summary>
            <div className="mt-3 space-y-3">
              <AnalysisDetailBlocks analysis={analysis} run={run} t={t} />
            </div>
          </details>
        ) : (
          <div className="space-y-3">
            <AnalysisDetailBlocks analysis={analysis} run={run} t={t} />
          </div>
        )}
      </div>
    </section>
  );
}

function TokenSummary({
  sample,
  t,
}: {
  sample: DubiasSample;
  t: TFunction;
}) {
  const input = sample.input_tokens ?? 0;
  const output = sample.output_tokens ?? 0;
  const reasoning = sample.reasoning_tokens ?? 0;
  const cached = sample.cached_tokens ?? 0;
  if (!input && !output && !reasoning && !cached) return null;
  return (
    <span className="tabular-nums text-muted-foreground">
      {t("intelligenceCheck.historyDialog.tokensLabel")}
      {input} / {output} / {reasoning}
      {cached ? ` / ${cached}` : ""}
    </span>
  );
}

function AttemptsDetails({
  sample,
  t,
}: {
  sample: DubiasSample;
  t: TFunction;
}) {
  const attempts = sample.attempts ?? [];
  if (attempts.length <= 1) return null;
  return (
    <details className="rounded-lg border border-border/65 bg-muted/20 px-2.5 py-1.5">
      <summary className="flex cursor-pointer list-none items-center gap-1.5 text-[11px] font-medium text-muted-foreground hover:text-foreground [&::-webkit-details-marker]:hidden">
        <ChevronRight className="size-3 transition-transform [[open]>&]:rotate-90" />
        <span>
          {t("intelligenceCheck.samples.attempts", { count: attempts.length })}
        </span>
      </summary>
      <div className="mt-2 space-y-1">
        {attempts.map((attempt) => (
          <div
            key={attempt.attempt}
            className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded border border-border/50 bg-card px-2 py-1 text-[11px]"
          >
            <span className="font-medium text-foreground">
              {t("intelligenceCheck.samples.attempt", {
                attempt: attempt.attempt,
              })}
            </span>
            <span
              className={cn(
                "rounded-full border px-1.5 py-0.5 text-[10px]",
                sampleStateTone(attempt.state),
              )}
            >
              {intelligenceSampleStateLabel(attempt.state, t)}
            </span>
            <span className="tabular-nums text-muted-foreground">
              {t("intelligenceCheck.samples.numbers", {
                parsed: attempt.parsed_numbers,
                minimum: attempt.minimum_numbers,
              })}
            </span>
            {attempt.duration_ms > 0 && (
              <span className="text-muted-foreground">
                {formatIntelligenceDurationMs(attempt.duration_ms, t)}
              </span>
            )}
            {attempt.response_model && (
              <span className="break-all font-mono text-muted-foreground">
                {attempt.response_model}
              </span>
            )}
            {attempt.error && (
              <span className="break-all text-destructive">{attempt.error}</span>
            )}
          </div>
        ))}
      </div>
    </details>
  );
}

export function IntelligenceSamplesDetails({
  run,
  t,
  compact = false,
}: {
  run: IntelligenceRun;
  t: TFunction;
  compact?: boolean;
}) {
  const samples = Array.isArray(run.samples) ? run.samples : [];
  const challenges = Array.isArray(run.challenges) ? run.challenges : [];
  const entries =
    samples.length > 0
      ? samples.map((sample) => ({
          sample,
          challenge:
            challenges.find((item) => item.id === sample.challenge_id) ??
            challenges[sample.index],
        }))
      : challenges.map((challenge) => ({ sample: null, challenge }));
  if (entries.length === 0) return null;
  const acceptedCount = entries.filter(
    (entry) => entry.sample?.accepted || entry.sample?.state === "complete",
  ).length;

  return (
    <section className="space-y-2 rounded-xl border border-border/75 bg-card p-3.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="text-sm font-semibold text-foreground">
          {t("intelligenceCheck.samples.title")}
        </h3>
        <span className="rounded-full border border-border/70 bg-muted/40 px-2 py-0.5 text-[11px] tabular-nums text-muted-foreground">
          {t("intelligenceCheck.samples.summary", {
            accepted: acceptedCount,
            total: entries.length,
          })}
        </span>
      </div>
      <div className="space-y-2">
        {entries.map(({ sample, challenge }, rowIndex) => {
          const index = sample?.index ?? rowIndex;
          const state = sample?.state || "";
          const accepted = Boolean(sample?.accepted);
          const challengeID =
            sample?.challenge_id || challenge?.id || `#${index + 1}`;
          const expectedCount =
            sample?.expected_count ?? challenge?.expected_count;
          const parsed = sample?.parsed_numbers ?? 0;
          const minimum = sample?.minimum_numbers ?? 0;
          const error = sample?.error;
          const output = sample?.output || "";
          return (
            <article
              key={`${challengeID}-${index}`}
              className="space-y-2 rounded-lg border border-border/65 bg-muted/20 p-2.5 text-xs"
            >
              <div className="flex flex-wrap items-center gap-2">
                <span className="font-medium text-foreground">
                  {t("intelligenceCheck.samples.index", { index: index + 1 })}
                </span>
                <span className="break-all font-mono text-[10px] text-muted-foreground">
                  {challengeID}
                </span>
                <span
                  className={cn(
                    "rounded-full border px-1.5 py-0.5 text-[10px] font-medium",
                    sampleStateTone(state),
                  )}
                >
                  {intelligenceSampleStateLabel(state, t)}
                </span>
                <span
                  className={cn(
                    "rounded-full border px-1.5 py-0.5 text-[10px]",
                    accepted
                      ? "border-emerald-500/25 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                      : "border-amber-500/25 bg-amber-500/10 text-amber-700 dark:text-amber-300",
                  )}
                >
                  {accepted
                    ? t("intelligenceCheck.samples.accepted")
                    : t("intelligenceCheck.samples.rejected")}
                </span>
                {expectedCount !== undefined && (
                  <span className="text-[11px] tabular-nums text-muted-foreground">
                    {t("intelligenceCheck.samples.expected", {
                      count: expectedCount,
                    })}
                  </span>
                )}
              </div>

              <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-[11px]">
                <span className="tabular-nums text-muted-foreground">
                  {t("intelligenceCheck.samples.numbers", {
                    parsed,
                    minimum,
                  })}
                </span>
                {sample && sample.duration_ms > 0 && (
                  <span className="tabular-nums text-muted-foreground">
                    {t("intelligenceCheck.samples.duration", {
                      duration: formatIntelligenceDurationMs(
                        sample.duration_ms,
                        t,
                      ),
                    })}
                  </span>
                )}
                {sample?.response_model && (
                  <span className="break-all font-mono text-muted-foreground">
                    {t("intelligenceCheck.samples.responseModel", {
                      model: sample.response_model,
                    })}
                  </span>
                )}
                {sample && <TokenSummary sample={sample} t={t} />}
              </div>

              {error && (
                <p className="break-words rounded-md border border-destructive/25 bg-destructive/8 px-2 py-1 text-[11px] text-destructive">
                  {t("intelligenceCheck.samples.error", { error })}
                </p>
              )}

              {!compact && challenge?.prompt && (
                <details className="rounded-lg border border-border/60 bg-card px-2.5 py-1.5">
                  <summary className="flex cursor-pointer list-none items-center justify-between gap-2 text-[11px] font-medium text-muted-foreground hover:text-foreground [&::-webkit-details-marker]:hidden">
                    <span className="inline-flex items-center gap-1.5">
                      <ChevronRight className="size-3 transition-transform [[open]>&]:rotate-90" />
                      {t("intelligenceCheck.samples.prompt")}
                    </span>
                    <CopyButton
                      text={challenge.prompt}
                      label={t("intelligenceCheck.runDialog.copyPromptAria")}
                      t={t}
                    />
                  </summary>
                  <pre className="mt-2 max-h-48 overflow-auto overscroll-contain whitespace-pre-wrap break-words font-sans text-xs leading-relaxed text-foreground [overflow-wrap:anywhere]">
                    {challenge.prompt}
                  </pre>
                </details>
              )}

              {!compact && output && (
                <div className="space-y-1">
                  <div className="flex items-center justify-between gap-2">
                    <span className="text-[11px] font-medium text-muted-foreground">
                      {t("intelligenceCheck.samples.output")}
                    </span>
                    <CopyButton
                      text={output}
                      label={t("intelligenceCheck.samples.copyOutputAria")}
                      t={t}
                    />
                  </div>
                  <pre className="max-h-40 overflow-auto overscroll-contain whitespace-pre-wrap break-words rounded-md border border-border/60 bg-card p-2.5 font-sans text-xs [overflow-wrap:anywhere]">
                    {output}
                  </pre>
                </div>
              )}

              {sample && <AttemptsDetails sample={sample} t={t} />}
            </article>
          );
        })}
      </div>
    </section>
  );
}
