import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useSearchParams } from "react-router-dom";
import { useTranslation } from "react-i18next";
import type { TFunction } from "i18next";
import {
  Activity,
  AlertTriangle,
  ArrowRight,
  CheckCircle2,
  ChevronRight,
  Clock3,
  Fingerprint,
  FlaskConical,
  Gauge,
  Info,
  Layers,
  Loader2,
  PauseCircle,
  RotateCcw,
  Save,
  ShieldAlert,
  ShieldCheck,
  SlidersHorizontal,
  XCircle,
} from "lucide-react";
import { api } from "../api";
import PageHeader from "../components/PageHeader";
import StateShell from "../components/StateShell";
import ChannelLogo from "../components/ChannelLogo";
import AccountIntelligenceHistoryDialog from "../components/AccountIntelligenceHistoryDialog";
import IntelligenceRunDialog from "../components/IntelligenceRunDialog";
import { Button } from "../components/ui/button";
import { Input } from "../components/ui/input";
import { Switch } from "../components/ui/switch";
import { Select } from "../components/ui/select";
import { ValuePill } from "../components/ui/beautiful";
import { useToast } from "../hooks/useToast";
import { getErrorMessage } from "../utils/error";
import { refreshIntelligenceBars } from "../hooks/useIntelligenceBars";
import { cn } from "../lib/utils";
import {
  DEFAULT_CONFIDENCE_THRESHOLD,
  formatConfidence,
  formatIntelligenceDuration,
  intelligenceTargetConflict,
  type IntelligenceChannel,
  type IntelligenceSettings,
  type IntelligenceTargetConflict,
} from "../lib/intelligenceCheck";
import "./intelligence-check.css";

type ChannelMeta = {
  channel: IntelligenceChannel;
  label: string;
  modelKey:
    | "gpt_model"
    | "claude_model"
    | "grok_model"
    | "antigravity_model"
    | "kiro_model"
    | "opencode_model";
  defaultModel: string;
  defaultEnabled: boolean;
  noteKey?: "codex" | "grok" | "antigravity";
};

const CHANNELS: readonly ChannelMeta[] = [
  {
    channel: "codex",
    label: "GPT / Codex",
    modelKey: "gpt_model",
    defaultModel: "gpt-6-astra",
    defaultEnabled: true,
    noteKey: "codex",
  },
  {
    channel: "claude",
    label: "Claude",
    modelKey: "claude_model",
    defaultModel: "claude-sonnet-4-6",
    defaultEnabled: true,
  },
  {
    channel: "grok",
    label: "Grok",
    modelKey: "grok_model",
    defaultModel: "grok-4.5",
    defaultEnabled: false,
    noteKey: "grok",
  },
  {
    channel: "antigravity",
    label: "Antigravity",
    modelKey: "antigravity_model",
    defaultModel: "gemini-4-hydrogen-medium",
    defaultEnabled: false,
    noteKey: "antigravity",
  },
  {
    channel: "kiro",
    label: "Kiro",
    modelKey: "kiro_model",
    defaultModel: "claude-sonnet-4.6",
    defaultEnabled: false,
  },
  {
    channel: "opencode",
    label: "OpenCode",
    modelKey: "opencode_model",
    defaultModel: "glm-5.3",
    defaultEnabled: false,
  },
];

const CHANNEL_DISPLAY_NAMES: Record<string, string> = {
  codex: "Codex",
  claude: "Claude",
  grok: "Grok",
  antigravity: "Antigravity",
  kiro: "Kiro",
  opencode: "OpenCode",
};

const REASONING_VALUES = [
  "",
  "none",
  "minimal",
  "low",
  "medium",
  "high",
  "xhigh",
  "max",
  "ultra",
] as const;

function withConfidenceDefaults(settings: IntelligenceSettings): IntelligenceSettings {
  const threshold = settings.confidence_threshold;
  return {
    ...settings,
    confidence_threshold:
      typeof threshold === "number" && Number.isFinite(threshold)
        ? threshold
        : DEFAULT_CONFIDENCE_THRESHOLD,
  };
}

type NumericSettingKey =
  | "pause_initial_seconds"
  | "pause_max_seconds"
  | "recovery_initial_seconds"
  | "recovery_min_seconds"
  | "interval_seconds"
  | "retry_seconds"
  | "timeout_seconds"
  | "concurrency"
  | "retention"
  | "degrade_threshold"
  | "recover_threshold";

function Field({
  id,
  label,
  meta,
  hint,
  error,
  children,
  className,
}: {
  id: string;
  label: string;
  meta?: ReactNode;
  hint?: string;
  error?: string;
  children: ReactNode;
  className?: string;
}) {
  return (
    <div className={cn("ic-field", className)}>
      <div className="ic-field-head">
        <label htmlFor={id} className="ic-field-label">
          {label}
        </label>
        {meta}
      </div>
      {children}
      {error ? (
        <span role="alert" className="text-xs text-destructive">
          {error}
        </span>
      ) : hint ? (
        <span className="ic-field-hint">{hint}</span>
      ) : null}
    </div>
  );
}

function isChannelEnabled(
  settings: IntelligenceSettings,
  channel: IntelligenceChannel,
  defaultEnabled: boolean,
): boolean {
  const explicit = settings.channels?.[channel];
  return explicit !== undefined ? explicit : defaultEnabled;
}

function summarizeChangedSections(
  current: IntelligenceSettings | null,
  saved: IntelligenceSettings | null,
  t: TFunction,
): string[] {
  if (!current || !saved) return [];
  const parts: string[] = [];
  if (
    current.enabled !== saved.enabled ||
    current.new_accounts_enabled !== saved.new_accounts_enabled ||
    current.gpt_model !== saved.gpt_model ||
    current.claude_model !== saved.claude_model ||
    current.grok_model !== saved.grok_model ||
    current.antigravity_model !== saved.antigravity_model ||
    current.kiro_model !== saved.kiro_model ||
    current.opencode_model !== saved.opencode_model ||
    current.reasoning_effort !== saved.reasoning_effort ||
    current.confidence_threshold !== saved.confidence_threshold ||
    JSON.stringify(current.channels ?? null) !==
      JSON.stringify(saved.channels ?? null)
  ) {
    parts.push(t("intelligenceCheck.modelsCard.title"));
  }
  if (
    current.interval_seconds !== saved.interval_seconds ||
    current.retry_seconds !== saved.retry_seconds ||
    current.timeout_seconds !== saved.timeout_seconds ||
    current.concurrency !== saved.concurrency ||
    current.retention !== saved.retention ||
    current.adaptive_enabled !== saved.adaptive_enabled ||
    current.pause_initial_seconds !== saved.pause_initial_seconds ||
    current.pause_max_seconds !== saved.pause_max_seconds ||
    current.recovery_initial_seconds !== saved.recovery_initial_seconds ||
    current.recovery_min_seconds !== saved.recovery_min_seconds
  ) {
    parts.push(t("intelligenceCheck.scheduleCard.title"));
  }
  if (
    current.action !== saved.action ||
    current.degrade_threshold !== saved.degrade_threshold ||
    current.recover_threshold !== saved.recover_threshold ||
    current.target_group_id !== saved.target_group_id
  ) {
    parts.push(t("intelligenceCheck.policyCard.title"));
  }
  return parts;
}

export default function IntelligenceCheck() {
  const { t } = useTranslation();
  const baseId = useId();
  const [params, setParams] = useSearchParams();
  const accountID = Number(params.get("account_id")) || undefined;
  const runID = Number(params.get("run")) || null;
  const [settings, setSettings] = useState<IntelligenceSettings | null>(null);
  const [saved, setSaved] = useState<IntelligenceSettings | null>(null);
  const [groups, setGroups] = useState<
    { id: number; name: string; channel?: string }[]
  >([]);
  const [targetConflict, setTargetConflict] =
    useState<IntelligenceTargetConflict | null>(null);
  const conflictPanel = useRef<HTMLDivElement>(null);
  const [configError, setConfigError] = useState("");
  const [loading, setLoading] = useState(true);
  const [reloadToken, setReloadToken] = useState(0);
  const [busy, setBusy] = useState(false);
  const { showToast } = useToast();

  const dirty =
    !!settings && JSON.stringify(settings) !== JSON.stringify(saved);

  const changedSections = useMemo(
    () => summarizeChangedSections(settings, saved, t),
    [settings, saved, t],
  );

  const reasoningOptions = useMemo(
    () =>
      REASONING_VALUES.map((value) => ({
        value,
        label:
          value === ""
            ? t("intelligenceCheck.modelsCard.reasoningDefault")
            : value,
      })),
    [t],
  );

  const actionOptions = useMemo(
    () =>
      [
        {
          value: "none" as const,
          title: t("intelligenceCheck.action.none"),
          desc: t("intelligenceCheck.action.noneDesc"),
        },
        {
          value: "pause" as const,
          title: t("intelligenceCheck.action.pause"),
          desc: t("intelligenceCheck.action.pauseDesc"),
        },
        {
          value: "switch_group" as const,
          title: t("intelligenceCheck.action.switch_group"),
          desc: t("intelligenceCheck.action.switch_groupDesc"),
        },
      ] as const,
    [t],
  );

  useEffect(() => {
    if (targetConflict) {
      conflictPanel.current?.scrollIntoView({
        behavior: "smooth",
        block: "center",
      });
    }
  }, [targetConflict]);

  useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    void Promise.all([
      api.getIntelligenceSettings(controller.signal),
      api.listAccountGroups(),
    ])
      .then(([config, result]) => {
        if (controller.signal.aborted) return;
        const normalized = withConfidenceDefaults(config);
        setSettings(normalized);
        setSaved(normalized);
        setGroups(result.groups ?? []);
        setConfigError("");
      })
      .catch((e) => {
        if (!controller.signal.aborted) setConfigError(getErrorMessage(e));
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });
    return () => controller.abort();
  }, [reloadToken]);

  useEffect(() => {
    if (!dirty) return;
    const handler = (event: BeforeUnloadEvent) => {
      event.preventDefault();
    };
    window.addEventListener("beforeunload", handler);
    return () => window.removeEventListener("beforeunload", handler);
  }, [dirty]);

  const change = useCallback(
    <K extends keyof IntelligenceSettings>(
      key: K,
      value: IntelligenceSettings[K],
    ) => {
      if (key === "action" || key === "target_group_id") {
        setTargetConflict(null);
      }
      setSettings((s) => (s ? { ...s, [key]: value } : s));
    },
    [],
  );

  const toggleChannel = useCallback(
    (channel: IntelligenceChannel, value: boolean) => {
      setSettings((s) => {
        if (!s) return s;
        return {
          ...s,
          channels: {
            ...(s.channels ?? {}),
            codex: s.channels?.codex ?? true,
            claude: s.channels?.claude ?? true,
            grok: s.channels?.grok ?? false,
            antigravity: s.channels?.antigravity ?? false,
            [channel]: value,
          },
        };
      });
    },
    [],
  );

  const mutate = useCallback(
    async (fn: () => Promise<unknown>, message: string) => {
      setBusy(true);
      try {
        await fn();
        showToast(message);
      } catch (e) {
        const conflict = intelligenceTargetConflict(e);
        if (conflict) setTargetConflict(conflict);
        showToast(
          conflict
            ? t("intelligenceCheck.toast.conflict", {
                count: conflict.conflict_count,
              })
            : getErrorMessage(e),
          "error",
        );
      } finally {
        setBusy(false);
      }
    },
    [showToast, t],
  );

  const confidenceError = useMemo(() => {
    if (!settings) return "";
    const value = settings.confidence_threshold;
    if (!Number.isFinite(value) || value < 0 || value > 1) {
      return t("intelligenceCheck.modelsCard.confidenceThresholdError");
    }
    return "";
  }, [settings, t]);

  const adaptiveBoundsError = useMemo(() => {
    if (!settings?.adaptive_enabled) return "";
    if (settings.pause_max_seconds < settings.pause_initial_seconds) {
      return t("intelligenceCheck.scheduleCard.boundsErrorPauseMax");
    }
    if (settings.recovery_min_seconds > settings.recovery_initial_seconds) {
      return t("intelligenceCheck.scheduleCard.boundsErrorRecoveryMin");
    }
    if (settings.recovery_initial_seconds > settings.pause_initial_seconds) {
      return t("intelligenceCheck.scheduleCard.boundsErrorRecoveryInitial");
    }
    return "";
  }, [settings, t]);

  const validationError = confidenceError || adaptiveBoundsError;

  const save = useCallback(async () => {
    if (!settings || !dirty || busy) return;
    if (validationError) {
      showToast(validationError, "error");
      return;
    }
    await mutate(async () => {
      // Keep the legacy questions/judge_mode values from the loaded settings
      // so older backends can still validate and store the full payload.
      const payload: IntelligenceSettings = {
        ...settings,
        questions: settings.questions ?? saved?.questions,
        judge_mode: settings.judge_mode ?? saved?.judge_mode,
      };
      const next = withConfidenceDefaults(
        await api.saveIntelligenceSettings(payload),
      );
      setSettings(next);
      setSaved(next);
      setTargetConflict(null);
    }, t("intelligenceCheck.toast.saved"));
  }, [
    busy,
    dirty,
    mutate,
    saved,
    settings,
    showToast,
    t,
    validationError,
  ]);

  const discardChanges = useCallback(() => {
    if (!saved) return;
    setSettings(saved);
    setTargetConflict(null);
    showToast(t("intelligenceCheck.toast.discarded"));
  }, [saved, showToast, t]);

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.isComposing) return;
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "s") {
        if (!dirty || busy || !settings) return;
        event.preventDefault();
        void save();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [dirty, busy, settings, save]);

  const disableConflicts = () =>
    mutate(async () => {
      if (!targetConflict) return;
      await api.setIntelligenceAccounts(
        targetConflict.conflicts.map((a) => a.account_id),
        false,
      );
      refreshIntelligenceBars();
      setTargetConflict(null);
    }, t("intelligenceCheck.toast.conflictsDisabled"));

  const scrollToSection = (elementId: string) => {
    const el = document.getElementById(elementId);
    el?.scrollIntoView({ behavior: "smooth", block: "start" });
  };

  const enabledChannels = useMemo(() => {
    if (!settings) return [];
    return CHANNELS.filter((item) =>
      isChannelEnabled(settings, item.channel, item.defaultEnabled),
    );
  }, [settings]);

  const targetGroupName = useMemo(() => {
    if (!settings?.target_group_id) return "";
    return (
      groups.find((g) => g.id === settings.target_group_id)?.name ||
      `#${settings.target_group_id}`
    );
  }, [groups, settings?.target_group_id]);

  const eligibleGroups = useMemo(
    () =>
      groups.filter(
        (g) =>
          !g.channel ||
          [
            "codex",
            "claude",
            "grok",
            "antigravity",
            "kiro",
            "opencode",
          ].includes(g.channel),
      ),
    [groups],
  );

  const renderNumericField = (
    key: NumericSettingKey,
    label: string,
    min: number,
    max: number,
    options?: { duration?: boolean; unitLabel?: string },
  ) => {
    const id = `${baseId}-${key}`;
    const value = settings?.[key];
    const metaText = options?.duration
      ? formatIntelligenceDuration(value, t)
      : options?.unitLabel;
    return (
      <Field
        id={id}
        label={label}
        meta={metaText ? <span className="ic-field-meta">{metaText}</span> : null}
      >
        <Input
          id={id}
          type="number"
          inputMode="numeric"
          min={min}
          max={max}
          value={value ?? ""}
          onChange={(e) => change(key, Number(e.target.value))}
          className="font-mono tabular-nums"
        />
      </Field>
    );
  };

  return (
    <div className="intelligence-page">
      <PageHeader
        title={t("intelligenceCheck.title")}
        description={t("intelligenceCheck.description")}
        titleAdornment={
          settings ? (
            <div className="flex flex-wrap items-center gap-1.5">
              <ValuePill
                tone={settings.enabled ? "success" : "neutral"}
                dot
                pulse={settings.enabled}
              >
                {settings.enabled
                  ? t("intelligenceCheck.header.autoEnabledBadge")
                  : t("intelligenceCheck.header.manualOnlyBadge")}
              </ValuePill>
              <span className="rounded-full border border-border/75 bg-muted/45 px-2 py-0.5 font-mono text-[11px] tabular-nums text-muted-foreground">
                rev.{settings.revision}
              </span>
            </div>
          ) : null
        }
        actions={
          <div className="flex flex-wrap items-center gap-2">
            {dirty && (
              <>
                <ValuePill tone="warning" dot>
                  {t("intelligenceCheck.header.unsavedBadge")}
                </ValuePill>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={busy}
                  onClick={discardChanges}
                >
                  <RotateCcw className="size-3.5" />
                  {t("intelligenceCheck.header.discardChanges")}
                </Button>
              </>
            )}
            <Button
              type="button"
              onClick={() => void save()}
              disabled={!settings || busy || !dirty || Boolean(validationError)}
            >
              {busy ? (
                <Loader2 className="size-4 animate-spin" />
              ) : (
                <Save className="size-4" />
              )}
              {t("intelligenceCheck.header.saveConfig")}
            </Button>
          </div>
        }
      />

      {configError && !settings ? (
        <StateShell
          variant="page"
          error={t("intelligenceCheck.loading.errorBanner", {
            error: configError,
          })}
          errorTitle={t("intelligenceCheck.loading.errorTitle")}
          onRetry={() => setReloadToken((n) => n + 1)}
        >
          {null}
        </StateShell>
      ) : loading && !settings ? (
        <StateShell
          variant="page"
          loading
          loadingTitle={t("intelligenceCheck.loading.title")}
          loadingDescription={t("intelligenceCheck.loading.description")}
        >
          {null}
        </StateShell>
      ) : null}

      {configError && settings && (
        <div
          role="alert"
          className="mb-4 flex flex-wrap items-center justify-between gap-2 rounded-xl border border-destructive/40 bg-destructive/8 px-4 py-3 text-sm text-destructive"
        >
          <span>
            {t("intelligenceCheck.loading.errorBanner", { error: configError })}
          </span>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() => setReloadToken((n) => n + 1)}
          >
            {t("intelligenceCheck.loading.retry")}
          </Button>
        </div>
      )}

      {settings && (
        <>
          {/* ===== Top At-a-Glance Strategy Overview ===== */}
          <div
            className="ic-overview-grid"
            aria-label={t("intelligenceCheck.overview.ariaLabel")}
          >
            <button
              type="button"
              className="ic-kpi-card"
              data-tone={settings.enabled ? "active" : "neutral"}
              onClick={() => scrollToSection("ic-card-models")}
            >
              <div className="ic-kpi-top">
                <span className="ic-kpi-label">
                  {t("intelligenceCheck.overview.autoStatusLabel")}
                </span>
                <span className="ic-kpi-icon">
                  <FlaskConical className="size-4" />
                </span>
              </div>
              <div className="ic-kpi-value">
                <span>
                  {settings.enabled
                    ? t("intelligenceCheck.overview.running")
                    : t("intelligenceCheck.overview.closed")}
                </span>
              </div>
              <div className="ic-kpi-sub">
                <span className="truncate">
                  {settings.new_accounts_enabled
                    ? t("intelligenceCheck.overview.newAccountsOn")
                    : t("intelligenceCheck.overview.newAccountsOff")}
                </span>
              </div>
            </button>

            <button
              type="button"
              className="ic-kpi-card"
              data-tone={enabledChannels.length > 0 ? "primary" : "warning"}
              onClick={() => scrollToSection("ic-card-sources")}
            >
              <div className="ic-kpi-top">
                <span className="ic-kpi-label">
                  {t("intelligenceCheck.overview.activeSourcesLabel")}
                </span>
                <span className="ic-kpi-icon">
                  <Layers className="size-4" />
                </span>
              </div>
              <div className="ic-kpi-value">
                <span>{enabledChannels.length}</span>
                <span className="text-sm font-normal text-muted-foreground">
                  / {CHANNELS.length}
                </span>
              </div>
              <div className="ic-kpi-sub">
                {enabledChannels.length > 0 ? (
                  <span className="inline-flex items-center gap-1.5 truncate">
                    <span className="inline-flex items-center gap-1">
                      {enabledChannels.slice(0, 4).map((ch) => (
                        <ChannelLogo
                          key={ch.channel}
                          channel={ch.channel}
                          size={13}
                        />
                      ))}
                    </span>
                    <span className="truncate">
                      {enabledChannels
                        .map((c) => CHANNEL_DISPLAY_NAMES[c.channel] ?? c.label)
                        .join(" · ")}
                    </span>
                  </span>
                ) : (
                  <span>{t("intelligenceCheck.overview.noActiveSources")}</span>
                )}
              </div>
            </button>

            <button
              type="button"
              className="ic-kpi-card"
              data-tone={settings.adaptive_enabled ? "primary" : "neutral"}
              onClick={() => scrollToSection("ic-card-schedule")}
            >
              <div className="ic-kpi-top">
                <span className="ic-kpi-label">
                  {t("intelligenceCheck.overview.scheduleLabel")}
                </span>
                <span className="ic-kpi-icon">
                  <Gauge className="size-4" />
                </span>
              </div>
              <div className="ic-kpi-value">
                <span>
                  {formatIntelligenceDuration(settings.interval_seconds, t)}
                </span>
              </div>
              <div className="ic-kpi-sub">
                <span className="truncate">
                  {t("intelligenceCheck.overview.scheduleSub", {
                    concurrency: settings.concurrency,
                    mode: settings.adaptive_enabled
                      ? t("intelligenceCheck.overview.adaptiveOn")
                      : t("intelligenceCheck.overview.fixedInterval"),
                  })}
                </span>
              </div>
            </button>

            <button
              type="button"
              className="ic-kpi-card"
              data-tone={
                settings.enabled && validationError
                  ? "warning"
                  : settings.action !== "none"
                    ? "primary"
                    : "neutral"
              }
              onClick={() => scrollToSection("ic-card-models")}
            >
              <div className="ic-kpi-top">
                <span className="ic-kpi-label">
                  {t("intelligenceCheck.overview.confidenceLabel")}
                </span>
                <span className="ic-kpi-icon">
                  <Fingerprint className="size-4" />
                </span>
              </div>
              <div className="ic-kpi-value">
                <span>{formatConfidence(settings.confidence_threshold)}</span>
                <span className="text-sm font-normal text-muted-foreground">
                  {t("intelligenceCheck.overview.confidenceUnit")}
                </span>
              </div>
              <div className="ic-kpi-sub">
                <span className="truncate">
                  {settings.action === "none"
                    ? t("intelligenceCheck.overview.recordOnly")
                    : t("intelligenceCheck.overview.actionSummary", {
                        threshold: settings.degrade_threshold,
                        action: t(`intelligenceCheck.action.${settings.action}`),
                      })}
                </span>
              </div>
            </button>
          </div>

          {/* ===== Main Configuration Workspace ===== */}
          <div className="min-w-0">
            <section
              aria-labelledby="intelligence-settings-title"
              className="min-w-0 space-y-4"
            >
              <div className="space-y-1.5">
                <div className="ic-section-head">
                  <div className="ic-section-title-group">
                    <h2
                      id="intelligence-settings-title"
                      className="ic-section-title"
                    >
                      {t("intelligenceCheck.configSection.title")}
                    </h2>
                  </div>
                </div>
                <p className="ic-section-caption flex items-start gap-1.5">
                  <Info className="mt-0.5 size-3.5 shrink-0" />
                  <span>{t("intelligenceCheck.configSection.proxyNote")}</span>
                </p>
              </div>

              {/* Card 1: Models, Sources & Judge Rules */}
              <div id="ic-card-models" className="ic-card">
                <div className="ic-card-header">
                  <div className="ic-card-heading">
                    <span className="ic-card-icon">
                      <SlidersHorizontal className="size-4" />
                    </span>
                    <div className="min-w-0">
                      <h3 className="text-sm font-semibold leading-tight text-foreground">
                        {t("intelligenceCheck.modelsCard.title")}
                      </h3>
                      <p className="mt-0.5 text-xs text-muted-foreground">
                        {t("intelligenceCheck.modelsCard.subtitle")}
                      </p>
                    </div>
                  </div>
                  <ValuePill
                    tone={settings.enabled ? "success" : "neutral"}
                    dot
                  >
                    {settings.enabled
                      ? t("intelligenceCheck.modelsCard.autoOnPill")
                      : t("intelligenceCheck.modelsCard.manualPill")}
                  </ValuePill>
                </div>

                <div className="ic-card-body space-y-5">
                  {/* Master Switch Deck */}
                  <div className="ic-toggle-deck">
                    <div
                      className="ic-toggle-tile"
                      data-active={settings.enabled}
                      data-tone="success"
                    >
                      <div className="min-w-0 space-y-1">
                        <div className="flex items-center gap-2 text-sm font-medium text-foreground">
                          <span>
                            {t("intelligenceCheck.modelsCard.masterSwitch")}
                          </span>
                        </div>
                        <p className="text-xs leading-relaxed text-muted-foreground">
                          {t("intelligenceCheck.modelsCard.masterSwitchDesc")}
                        </p>
                      </div>
                      <Switch
                        aria-label={t(
                          "intelligenceCheck.modelsCard.masterSwitch",
                        )}
                        checked={settings.enabled}
                        onCheckedChange={(v) => change("enabled", v)}
                      />
                    </div>

                    <div
                      className="ic-toggle-tile"
                      data-active={settings.new_accounts_enabled}
                    >
                      <div className="min-w-0 space-y-1">
                        <div className="text-sm font-medium text-foreground">
                          {t("intelligenceCheck.modelsCard.newAccountsSwitch")}
                        </div>
                        <p className="text-xs leading-relaxed text-muted-foreground">
                          {t(
                            "intelligenceCheck.modelsCard.newAccountsSwitchDesc",
                          )}
                        </p>
                      </div>
                      <Switch
                        aria-label={t(
                          "intelligenceCheck.modelsCard.newAccountsSwitch",
                        )}
                        checked={settings.new_accounts_enabled}
                        onCheckedChange={(v) =>
                          change("new_accounts_enabled", v)
                        }
                      />
                    </div>
                  </div>

                  {/* Unified Source + Model Matrix */}
                  <div id="ic-card-sources" className="space-y-3">
                    <div className="flex flex-wrap items-start justify-between gap-2 sm:flex-nowrap">
                      <div className="min-w-0 flex-1">
                        <h4 className="text-sm font-semibold text-foreground">
                          {t("intelligenceCheck.modelsCard.sourcesTitle")}
                        </h4>
                        <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">
                          {t("intelligenceCheck.modelsCard.sourcesDesc")}
                        </p>
                      </div>
                      <ValuePill
                        tone="primary"
                        count={`${enabledChannels.length}/${CHANNELS.length}`}
                        className="shrink-0"
                      >
                        {t("intelligenceCheck.modelsCard.enabledSourcesPill")}
                      </ValuePill>
                    </div>

                    <div className="ic-channel-grid">
                      {CHANNELS.map((item) => {
                        const enabled = isChannelEnabled(
                          settings,
                          item.channel,
                          item.defaultEnabled,
                        );
                        const inputId = `${baseId}-model-${item.channel}`;
                        const value =
                          item.modelKey === "gpt_model"
                            ? settings.gpt_model
                            : item.modelKey === "claude_model"
                              ? settings.claude_model
                              : (settings[item.modelKey] ?? item.defaultModel);
                        return (
                          <div
                            key={item.channel}
                            className="ic-channel-card"
                            data-enabled={enabled}
                          >
                            <div className="ic-channel-head">
                              <div className="ic-channel-brand">
                                <span className="ic-channel-logo-box">
                                  <ChannelLogo
                                    channel={item.channel}
                                    size={16}
                                  />
                                </span>
                                <div className="min-w-0">
                                  <div className="truncate text-sm font-semibold text-foreground">
                                    {item.label}
                                  </div>
                                  <div className="text-[11px] text-muted-foreground">
                                    {enabled
                                      ? t(
                                          "intelligenceCheck.modelsCard.channelAutoOn",
                                        )
                                      : t(
                                          "intelligenceCheck.modelsCard.channelManualOnly",
                                        )}
                                  </div>
                                </div>
                              </div>
                              <Switch
                                aria-label={t(
                                  "intelligenceCheck.modelsCard.channelSwitchAria",
                                  { label: item.label },
                                )}
                                checked={enabled}
                                onCheckedChange={(val) =>
                                  toggleChannel(item.channel, val)
                                }
                              />
                            </div>

                            <div className="ic-field">
                              <label
                                htmlFor={inputId}
                                className="text-xs font-medium text-muted-foreground"
                              >
                                {t(
                                  `intelligenceCheck.modelsCard.channelModels.${item.channel}`,
                                )}
                              </label>
                              <Input
                                id={inputId}
                                value={value}
                                placeholder={item.defaultModel}
                                autoCorrect="off"
                                autoCapitalize="none"
                                spellCheck={false}
                                className="h-8.5 font-mono text-xs"
                                onChange={(e) =>
                                  change(item.modelKey, e.target.value)
                                }
                              />
                              {item.noteKey && (
                                <span className="text-[11px] leading-snug text-muted-foreground/85">
                                  {t(
                                    `intelligenceCheck.modelsCard.channelNotes.${item.noteKey}`,
                                  )}
                                </span>
                              )}
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  </div>

                  {/* Fingerprint mechanism, confidence threshold + Reasoning Effort */}
                  <div className="space-y-4 border-t border-border/70 pt-4">
                    <div className="rounded-xl border border-border/75 bg-muted/25 px-4 py-3.5">
                      <div className="flex items-start gap-2.5">
                        <span className="mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-lg border border-primary/20 bg-primary/10 text-primary">
                          <Fingerprint className="size-3.5" />
                        </span>
                        <div className="min-w-0 space-y-2">
                          <div className="space-y-1">
                            <h4 className="text-sm font-semibold text-foreground">
                              {t(
                                "intelligenceCheck.modelsCard.fingerprintTitle",
                              )}
                            </h4>
                            <p className="text-xs leading-relaxed text-muted-foreground">
                              {t(
                                "intelligenceCheck.modelsCard.fingerprintDesc",
                              )}
                            </p>
                          </div>
                          <ul className="list-disc space-y-1 pl-4 text-xs leading-relaxed text-muted-foreground">
                            <li>
                              {t(
                                "intelligenceCheck.modelsCard.fingerprintPoint1",
                              )}
                            </li>
                            <li>
                              {t(
                                "intelligenceCheck.modelsCard.fingerprintPoint2",
                              )}
                            </li>
                            <li>
                              {t(
                                "intelligenceCheck.modelsCard.fingerprintPoint3",
                              )}
                            </li>
                          </ul>
                        </div>
                      </div>
                    </div>

                    <div className="max-w-xs">
                      <Field
                        id={`${baseId}-confidence-threshold`}
                        label={t(
                          "intelligenceCheck.modelsCard.confidenceThresholdLabel",
                        )}
                        meta={
                          <span className="ic-field-meta">
                            {formatConfidence(settings.confidence_threshold)}
                          </span>
                        }
                        hint={t(
                          "intelligenceCheck.modelsCard.confidenceThresholdHint",
                          {
                            percent: formatConfidence(
                              settings.confidence_threshold,
                            ),
                          },
                        )}
                        error={confidenceError || undefined}
                      >
                        <Input
                          id={`${baseId}-confidence-threshold`}
                          type="number"
                          inputMode="decimal"
                          min={0}
                          max={1}
                          step={0.01}
                          value={
                            Number.isFinite(settings.confidence_threshold)
                              ? settings.confidence_threshold
                              : ""
                          }
                          onChange={(e) =>
                            change(
                              "confidence_threshold",
                              Number(e.target.value),
                            )
                          }
                          aria-invalid={Boolean(confidenceError) || undefined}
                          className="font-mono tabular-nums"
                        />
                      </Field>
                    </div>

                    <div className="flex flex-col gap-3 rounded-xl border border-border/75 bg-muted/25 px-4 py-3 sm:flex-row sm:items-center sm:justify-between">
                      <div className="min-w-0 space-y-1">
                        <div className="flex flex-wrap items-center gap-2">
                          <label
                            htmlFor={`${baseId}-reasoning-effort`}
                            className="ic-field-label"
                          >
                            {t(
                              "intelligenceCheck.modelsCard.reasoningEffortLabel",
                            )}
                          </label>
                          <span className="ic-field-meta">
                            {t(
                              "intelligenceCheck.modelsCard.reasoningEffortTag",
                            )}
                          </span>
                        </div>
                        <p className="ic-field-hint">
                          {t(
                            "intelligenceCheck.modelsCard.reasoningEffortHint",
                          )}
                        </p>
                      </div>
                      <div className="w-full shrink-0 sm:w-44">
                        <Select
                          id={`${baseId}-reasoning-effort`}
                          aria-label={t(
                            "intelligenceCheck.modelsCard.reasoningEffortLabel",
                          )}
                          value={settings.reasoning_effort}
                          onValueChange={(v) => change("reasoning_effort", v)}
                          options={reasoningOptions}
                        />
                      </div>
                    </div>
                  </div>
                </div>
              </div>

              {/* Card 2: Frequency, Concurrency & Adaptive Backoff */}
              <div id="ic-card-schedule" className="ic-card">
                <div className="ic-card-header">
                  <div className="ic-card-heading">
                    <span className="ic-card-icon">
                      <Clock3 className="size-4" />
                    </span>
                    <div className="min-w-0">
                      <h3 className="text-sm font-semibold leading-tight text-foreground">
                        {t("intelligenceCheck.scheduleCard.title")}
                      </h3>
                      <p className="mt-0.5 text-xs text-muted-foreground">
                        {t("intelligenceCheck.scheduleCard.subtitle")}
                      </p>
                    </div>
                  </div>
                  <ValuePill
                    tone={settings.adaptive_enabled ? "info" : "neutral"}
                  >
                    {settings.adaptive_enabled
                      ? t("intelligenceCheck.scheduleCard.adaptiveBadge")
                      : t("intelligenceCheck.scheduleCard.fixedBadge")}
                  </ValuePill>
                </div>

                <div className="ic-card-body space-y-5">
                  <div className="grid gap-4 sm:grid-cols-3">
                    {renderNumericField(
                      "interval_seconds",
                      t("intelligenceCheck.scheduleCard.intervalSeconds"),
                      1,
                      86400,
                      { duration: true },
                    )}
                    {renderNumericField(
                      "retry_seconds",
                      t("intelligenceCheck.scheduleCard.retrySeconds"),
                      1,
                      86400,
                      { duration: true },
                    )}
                    {renderNumericField(
                      "timeout_seconds",
                      t("intelligenceCheck.scheduleCard.timeoutSeconds"),
                      1,
                      3600,
                      { duration: true },
                    )}
                  </div>

                  <div className="grid gap-4 sm:grid-cols-2">
                    {renderNumericField(
                      "concurrency",
                      t("intelligenceCheck.scheduleCard.concurrency"),
                      1,
                      100,
                      {
                        unitLabel: t(
                          "intelligenceCheck.scheduleCard.concurrencyUnit",
                        ),
                      },
                    )}
                    {renderNumericField(
                      "retention",
                      t("intelligenceCheck.scheduleCard.retention"),
                      1,
                      10000,
                      {
                        unitLabel: t(
                          "intelligenceCheck.scheduleCard.retentionUnit",
                        ),
                      },
                    )}
                  </div>

                  {/* Adaptive Probing Panel */}
                  <div
                    className="ic-adaptive-panel space-y-4"
                    data-active={settings.adaptive_enabled ?? false}
                  >
                    <div className="flex items-start justify-between gap-3">
                      <div className="flex items-start gap-2.5">
                        <span className="mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-lg border border-border/75 bg-card text-primary">
                          <Activity className="size-3.5" />
                        </span>
                        <div className="min-w-0">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="text-sm font-semibold text-foreground">
                              {t(
                                "intelligenceCheck.scheduleCard.adaptiveTitle",
                              )}
                            </span>
                            {settings.adaptive_enabled && (
                              <ValuePill tone="primary">
                                {t(
                                  "intelligenceCheck.scheduleCard.adaptiveEnabledPill",
                                )}
                              </ValuePill>
                            )}
                          </div>
                          <p className="mt-0.5 text-xs leading-relaxed text-muted-foreground">
                            {t("intelligenceCheck.scheduleCard.adaptiveDesc")}
                          </p>
                        </div>
                      </div>
                      <Switch
                        aria-label={t(
                          "intelligenceCheck.scheduleCard.adaptiveTitle",
                        )}
                        checked={settings.adaptive_enabled ?? false}
                        onCheckedChange={(v) => change("adaptive_enabled", v)}
                      />
                    </div>

                    {settings.adaptive_enabled && (
                      <div className="space-y-4 border-t border-border/70 pt-4">
                        <div className="ic-flow-strip">
                          <span className="text-[11px] font-medium text-muted-foreground">
                            {t("intelligenceCheck.scheduleCard.flowBackoff")}
                          </span>
                          <span className="ic-flow-node">
                            {formatIntelligenceDuration(
                              settings.pause_initial_seconds,
                              t,
                            )}
                          </span>
                          <ArrowRight className="size-3 text-muted-foreground" />
                          <span className="text-[11px] text-muted-foreground">
                            {t("intelligenceCheck.scheduleCard.flowDouble")}
                          </span>
                          <ArrowRight className="size-3 text-muted-foreground" />
                          <span className="ic-flow-node">
                            {t("intelligenceCheck.scheduleCard.flowCap", {
                              duration: formatIntelligenceDuration(
                                settings.pause_max_seconds,
                                t,
                              ),
                            })}
                          </span>
                          <span className="mx-1 text-border">|</span>
                          <span className="text-[11px] font-medium text-muted-foreground">
                            {t("intelligenceCheck.scheduleCard.flowRecovery")}
                          </span>
                          <span className="ic-flow-node">
                            {formatIntelligenceDuration(
                              settings.recovery_initial_seconds,
                              t,
                            )}
                          </span>
                          <ArrowRight className="size-3 text-muted-foreground" />
                          <span className="ic-flow-node">
                            {t("intelligenceCheck.scheduleCard.flowMin", {
                              duration: formatIntelligenceDuration(
                                settings.recovery_min_seconds,
                                t,
                              ),
                            })}
                          </span>
                        </div>

                        {adaptiveBoundsError && (
                          <div
                            role="alert"
                            className="flex items-center gap-2 rounded-lg border border-destructive/40 bg-destructive/8 px-3 py-2 text-xs text-destructive"
                          >
                            <AlertTriangle className="size-3.5 shrink-0" />
                            <span>{adaptiveBoundsError}</span>
                          </div>
                        )}

                        <div className="grid gap-4 sm:grid-cols-2">
                          {renderNumericField(
                            "pause_initial_seconds",
                            t(
                              "intelligenceCheck.scheduleCard.pauseInitialSeconds",
                            ),
                            1,
                            2592000,
                            { duration: true },
                          )}
                          {renderNumericField(
                            "pause_max_seconds",
                            t("intelligenceCheck.scheduleCard.pauseMaxSeconds"),
                            1,
                            2592000,
                            { duration: true },
                          )}
                          {renderNumericField(
                            "recovery_initial_seconds",
                            t(
                              "intelligenceCheck.scheduleCard.recoveryInitialSeconds",
                            ),
                            1,
                            2592000,
                            { duration: true },
                          )}
                          {renderNumericField(
                            "recovery_min_seconds",
                            t(
                              "intelligenceCheck.scheduleCard.recoveryMinSeconds",
                            ),
                            1,
                            2592000,
                            { duration: true },
                          )}
                        </div>

                        <p className="text-xs leading-relaxed text-muted-foreground">
                          {t("intelligenceCheck.scheduleCard.adaptiveNote")}
                        </p>
                      </div>
                    )}
                  </div>
                </div>
              </div>

              {/* Card 3: Auto Action Policy */}
              <div id="ic-card-policy" className="ic-card">
                <div className="ic-card-header">
                  <div className="ic-card-heading">
                    <span className="ic-card-icon">
                      <ShieldAlert className="size-4" />
                    </span>
                    <div className="min-w-0">
                      <h3 className="text-sm font-semibold leading-tight text-foreground">
                        {t("intelligenceCheck.policyCard.title")}
                      </h3>
                      <p className="mt-0.5 text-xs text-muted-foreground">
                        {t("intelligenceCheck.policyCard.subtitle")}
                      </p>
                    </div>
                  </div>
                  <ValuePill
                    tone={settings.action === "none" ? "neutral" : "warning"}
                    dot
                  >
                    {t(`intelligenceCheck.action.${settings.action}`)}
                  </ValuePill>
                </div>

                <div className="ic-card-body space-y-5">
                  <fieldset className="space-y-2.5">
                    <legend className="text-sm font-medium text-foreground">
                      {t("intelligenceCheck.policyCard.actionLegend")}
                    </legend>
                    <div className="ic-choice-grid">
                      {actionOptions.map((opt) => {
                        const selected = settings.action === opt.value;
                        return (
                          <label
                            key={opt.value}
                            className="ic-choice-card"
                            data-selected={selected}
                          >
                            <input
                              type="radio"
                              name={`${baseId}-action`}
                              value={opt.value}
                              checked={selected}
                              onChange={() => change("action", opt.value)}
                              className="sr-only"
                            />
                            <span className="flex items-center justify-between gap-2 text-sm font-medium text-foreground">
                              <span>{opt.title}</span>
                              {selected && (
                                <CheckCircle2 className="size-3.5 shrink-0 text-primary" />
                              )}
                            </span>
                            <span className="text-[11.5px] leading-relaxed text-muted-foreground">
                              {opt.desc}
                            </span>
                          </label>
                        );
                      })}
                    </div>
                  </fieldset>

                  <div className="grid gap-4 sm:grid-cols-2">
                    {renderNumericField(
                      "degrade_threshold",
                      t("intelligenceCheck.policyCard.degradeThreshold"),
                      1,
                      1000,
                      {
                        unitLabel: t(
                          "intelligenceCheck.policyCard.degradeUnit",
                        ),
                      },
                    )}
                    {renderNumericField(
                      "recover_threshold",
                      t("intelligenceCheck.policyCard.recoverThreshold"),
                      1,
                      1000,
                      {
                        unitLabel: t(
                          "intelligenceCheck.policyCard.recoverUnit",
                        ),
                      },
                    )}
                    {settings.action === "switch_group" && (
                      <Field
                        id={`${baseId}-target-group`}
                        label={t("intelligenceCheck.policyCard.targetGroup")}
                        className="sm:col-span-2"
                        hint={t("intelligenceCheck.policyCard.targetGroupHint")}
                      >
                        <Select
                          id={`${baseId}-target-group`}
                          aria-label={t(
                            "intelligenceCheck.policyCard.targetGroup",
                          )}
                          value={String(settings.target_group_id || "")}
                          onValueChange={(v) =>
                            change("target_group_id", Number(v))
                          }
                          placeholder={t(
                            "intelligenceCheck.policyCard.targetGroupPlaceholder",
                          )}
                          options={eligibleGroups.map((g) => ({
                            value: String(g.id),
                            label: t(
                              "intelligenceCheck.policyCard.groupOptionLabel",
                              {
                                name: g.name,
                                channel:
                                  CHANNEL_DISPLAY_NAMES[g.channel ?? "codex"] ??
                                  g.channel ??
                                  "Codex",
                              },
                            ),
                          }))}
                        />
                      </Field>
                    )}
                  </div>

                  {/* Live Policy Flow Summary */}
                  {settings.action !== "none" && (
                    <div className="ic-flow-strip">
                      <span className="ic-flow-node text-destructive">
                        <XCircle className="size-3.5" />
                        {t("intelligenceCheck.policyCard.flowDegrade", {
                          count: settings.degrade_threshold,
                        })}
                      </span>
                      <ArrowRight className="size-3.5 text-muted-foreground" />
                      <span className="ic-flow-node text-amber-700 dark:text-amber-300">
                        <PauseCircle className="size-3.5" />
                        {settings.action === "pause"
                          ? t("intelligenceCheck.policyCard.flowPause")
                          : targetGroupName
                            ? t(
                                "intelligenceCheck.policyCard.flowSwitchGroup",
                                { name: targetGroupName },
                              )
                            : t(
                                "intelligenceCheck.policyCard.flowSwitchGroupFallback",
                              )}
                      </span>
                      <ArrowRight className="size-3.5 text-muted-foreground" />
                      <span className="ic-flow-node text-emerald-700 dark:text-emerald-300">
                        <ShieldCheck className="size-3.5" />
                        {settings.action === "pause"
                          ? t("intelligenceCheck.policyCard.flowRecoverPause", {
                              count: settings.recover_threshold,
                            })
                          : t("intelligenceCheck.policyCard.flowRecoverGroup", {
                              count: settings.recover_threshold,
                            })}
                      </span>
                    </div>
                  )}

                  {/* Target Group Channel Conflict Panel */}
                  {targetConflict && (
                    <div
                      ref={conflictPanel}
                      role="alert"
                      className="space-y-3 rounded-xl border border-destructive/45 bg-destructive/[0.06] p-4 text-sm"
                    >
                      <div className="flex items-start gap-2.5">
                        <AlertTriangle className="mt-0.5 size-4 shrink-0 text-destructive" />
                        <div className="min-w-0 space-y-1">
                          <p className="font-semibold text-foreground">
                            {t("intelligenceCheck.policyCard.conflictTitle", {
                              count: targetConflict.conflict_count,
                            })}
                          </p>
                          <p className="text-xs leading-relaxed text-muted-foreground">
                            {t("intelligenceCheck.policyCard.conflictDesc", {
                              group:
                                groups.find(
                                  (g) =>
                                    g.id === targetConflict.target_group_id,
                                )?.name || `#${targetConflict.target_group_id}`,
                              channel: targetConflict.target_group_channel,
                            })}
                          </p>
                        </div>
                      </div>

                      <ul className="max-h-60 space-y-2 overflow-y-auto overscroll-contain pr-1">
                        {targetConflict.conflicts.map((account) => (
                          <li
                            key={account.account_id}
                            className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-border/75 bg-card px-3 py-2"
                          >
                            <span className="min-w-0 break-all text-xs font-medium text-foreground">
                              #{account.account_id} ·{" "}
                              {account.account_name ||
                                t(
                                  "intelligenceCheck.policyCard.unnamedAccount",
                                )}{" "}
                              · {account.channel}
                            </span>
                            <Button
                              type="button"
                              variant="outline"
                              size="xs"
                              disabled={busy}
                              onClick={() => {
                                const next = new URLSearchParams(params);
                                next.delete("run");
                                next.set(
                                  "account_id",
                                  String(account.account_id),
                                );
                                setParams(next);
                              }}
                            >
                              {t(
                                "intelligenceCheck.policyCard.viewAccountChecks",
                              )}
                            </Button>
                          </li>
                        ))}
                      </ul>

                      {targetConflict.conflict_count >
                        targetConflict.conflicts.length && (
                        <p className="text-xs text-muted-foreground">
                          {t("intelligenceCheck.policyCard.conflictMore", {
                            count: targetConflict.conflicts.length,
                          })}
                        </p>
                      )}

                      <div className="flex flex-wrap items-center gap-3 border-t border-destructive/20 pt-3">
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          disabled={busy}
                          onClick={() => void disableConflicts()}
                        >
                          {t("intelligenceCheck.policyCard.disableConflicts", {
                            count: targetConflict.conflicts.length,
                          })}
                        </Button>
                        <p className="text-xs text-muted-foreground">
                          {t(
                            "intelligenceCheck.policyCard.disableConflictsHint",
                          )}
                        </p>
                      </div>
                    </div>
                  )}

                  {/* Collapsible Policy Notes */}
                  <details className="ic-details">
                    <summary>
                      <ChevronRight className="ic-details-chevron size-4" />
                      <span>
                        {t("intelligenceCheck.policyCard.rulesSummary")}
                      </span>
                    </summary>
                    <div className="ic-details-content">
                      <ul className="list-disc space-y-1 pl-4">
                        <li>{t("intelligenceCheck.policyCard.rule1")}</li>
                        <li>{t("intelligenceCheck.policyCard.rule2")}</li>
                        <li>{t("intelligenceCheck.policyCard.rule3")}</li>
                        <li>{t("intelligenceCheck.policyCard.rule4")}</li>
                      </ul>
                    </div>
                  </details>
                </div>
              </div>
            </section>
          </div>
        </>
      )}

      {/* Floating Unsaved Changes Action Bar */}
      {dirty && settings && (
        <div className="ic-save-bar" role="status" aria-live="polite">
          <div className="ic-save-bar-inner">
            <div className="flex min-w-0 items-center gap-2.5">
              <span className="size-2 shrink-0 animate-pulse rounded-full bg-amber-500" />
              <div className="min-w-0">
                <div className="flex flex-wrap items-center gap-2 text-xs font-semibold text-foreground">
                  <span>{t("intelligenceCheck.saveBar.title")}</span>
                  <span className="ic-kbd hidden sm:inline-flex">⌘/Ctrl+S</span>
                </div>
                {changedSections.length > 0 && (
                  <p className="mt-0.5 truncate text-[11px] text-muted-foreground">
                    {t("intelligenceCheck.saveBar.changed", {
                      sections: changedSections.join(" · "),
                    })}
                  </p>
                )}
              </div>
            </div>
            <div className="flex shrink-0 items-center gap-2 max-[540px]:w-full">
              <Button
                type="button"
                variant="outline"
                size="sm"
                disabled={busy}
                onClick={discardChanges}
                className="max-[540px]:flex-1"
              >
                <RotateCcw className="size-3.5" />
                {t("intelligenceCheck.saveBar.discard")}
              </Button>
              <Button
                type="button"
                size="sm"
                disabled={busy || Boolean(validationError)}
                onClick={() => void save()}
                className="max-[540px]:flex-1"
              >
                {busy ? (
                  <Loader2 className="size-3.5 animate-spin" />
                ) : (
                  <Save className="size-3.5" />
                )}
                {t("intelligenceCheck.saveBar.saveNow")}
              </Button>
            </div>
          </div>
        </div>
      )}

      <AccountIntelligenceHistoryDialog
        accountID={runID ? null : (accountID ?? null)}
        onClose={() => {
          const next = new URLSearchParams(params);
          next.delete("account_id");
          setParams(next);
        }}
      />
      <IntelligenceRunDialog
        id={runID}
        onClose={() => {
          const next = new URLSearchParams(params);
          next.delete("run");
          setParams(next);
        }}
      />
    </div>
  );
}
