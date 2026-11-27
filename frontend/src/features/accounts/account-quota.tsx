import type { TFunction } from "i18next";
import { Info } from "lucide-react";
import { useTranslation } from "react-i18next";

import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip";
import type { AccountDTO, BillingDTO, QuotaDTO } from "@/features/accounts/accounts-api";
import { cn } from "@/shared/lib/cn";
import { formatDateTime, formatNumber, formatTokenMillions } from "@/shared/lib/format";

export function AccountQuota({ quota, billing, locale }: { quota: QuotaDTO; billing?: BillingDTO; locale: string }) {
  const { t } = useTranslation();
  if (quota.type === "unknown") {
    return <span className="text-xs text-muted-foreground">{t("accountType.pending")}</span>;
  }
  if (quota.type !== "free") {
    return <BuildQuota quota={quota} billing={billing} locale={locale} />;
  }

  const percent = Math.min(100, Math.max(0, quota.usagePercent));
  const used = formatTokenMillions(quota.used, locale);
  const limit = formatTokenMillions(quota.limit, locale);
  const isEstimated = !quota.limitKnown;
  const recoveryDescription = quota.nextProbeAt
    ? t("accounts.waitingResetUntil", { time: formatDateTime(quota.nextProbeAt, locale) })
    : quota.status === "probing"
      ? t("accounts.probingQuota")
      : t("accounts.quotaResetUnknown");
  const usage = quota.limit > 0
    ? isEstimated ? t("accounts.freeEstimatedUsage", { used, limit }) : t("accounts.freeConfirmedUsage", { used, limit })
    : t("accounts.freeObservedUsage", { used });

  return (
    <div className="w-full min-w-0 space-y-1.5">
      <div className="flex items-start justify-between gap-3 text-[11px] font-normal">
        <div className="inline-flex min-w-0 items-center gap-1 text-muted-foreground">
          <span>{usage}</span>
          {isEstimated ? (
            <Tooltip>
              <TooltipTrigger asChild>
                <button type="button" className="inline-flex shrink-0 text-muted-foreground transition-colors hover:text-foreground" aria-label={t("accounts.freeEstimatedDescription")}>
                  <Info className="size-3.5" />
                </button>
              </TooltipTrigger>
              <TooltipContent className="max-w-80 space-y-1">
                <div>{t("accounts.freeEstimatedDescription")}</div>
                <div className="text-muted-foreground">{recoveryDescription}</div>
              </TooltipContent>
            </Tooltip>
          ) : null}
        </div>
        <span className="shrink-0 text-muted-foreground">{isEstimated ? "≈" : ""}{formatNumber(quota.usagePercent, locale, 1)}%</span>
      </div>
      <div className="h-1.5 overflow-hidden rounded-full bg-muted"><div className="h-full bg-primary" style={{ width: `${percent}%` }} /></div>
    </div>
  );
}

function BuildQuota({ quota, billing, locale }: { quota: QuotaDTO; billing?: BillingDTO; locale: string }) {
  const { t } = useTranslation();
  const percentageQuota = quota.unit === "percent";
  const hasWeekly = percentageQuota || billing?.usagePeriodType === "USAGE_PERIOD_TYPE_WEEKLY";
  const hasMonthly = !percentageQuota && quota.limit > 0;
  if (!hasWeekly && !hasMonthly) return <span className="text-xs text-muted-foreground">{t("accounts.paidQuotaUsage")}</span>;

  const weeklyPercent = Math.max(0, Math.min(100, percentageQuota ? quota.usagePercent : (billing?.creditUsagePercent ?? 0)));
  const monthlyPercent = Math.max(0, Math.min(100, quota.usagePercent));
  const weeklyPeriodEnd = quota.periodEnd ?? billing?.usagePeriodEnd;
  return (
    <div className="w-full min-w-0 space-y-1.5">
      <div className={cn("grid w-full min-w-0 divide-x divide-border/70", hasWeekly && hasMonthly ? "grid-cols-2" : "grid-cols-1")}>
        {hasWeekly ? (
          <Tooltip>
            <TooltipTrigger asChild>
              <button type="button" className="min-w-0 px-2 text-left font-normal first:pl-0 last:pr-0">
                <div className="flex items-center justify-between gap-1 text-[11px]"><span className="truncate text-muted-foreground">{t("accounts.weeklyQuota")}</span><span className="shrink-0 tabular-nums">{formatNumber(weeklyPercent, locale, 1)}%</span></div>
                <div className="mt-1.5 h-1.5 overflow-hidden rounded-full bg-muted"><div className="h-full bg-primary" style={{ width: `${weeklyPercent}%` }} /></div>
              </button>
            </TooltipTrigger>
            <TooltipContent>
              <div>{t("accounts.weeklyLimit", { percent: formatNumber(100 - weeklyPercent, locale, 1) })}</div>
              <div className="text-muted-foreground">{weeklyPeriodEnd ? t("accounts.quotaResetAt", { time: formatDateTime(weeklyPeriodEnd, locale) }) : t("accounts.quotaResetUnknown")}</div>
            </TooltipContent>
          </Tooltip>
        ) : null}
        {hasMonthly ? (
          <Tooltip>
            <TooltipTrigger asChild>
              <button type="button" className="min-w-0 px-2 text-left font-normal first:pl-0 last:pr-0">
                <div className="flex items-center justify-between gap-1 text-[11px]"><span className="truncate text-muted-foreground">{t("accounts.monthlyQuota")}</span><span className="shrink-0 tabular-nums">{formatNumber(quota.used, locale, 2)}/{formatNumber(quota.limit, locale, 2)}</span></div>
                <div className="mt-1.5 h-1.5 overflow-hidden rounded-full bg-muted"><div className="h-full bg-primary" style={{ width: `${monthlyPercent}%` }} /></div>
              </button>
            </TooltipTrigger>
            <TooltipContent>
              <div>{t("accounts.paidQuotaDetails", { remaining: formatNumber(quota.remaining, locale, 2) })}</div>
              <div className="text-muted-foreground">{billing?.billingPeriodEnd ? t("accounts.quotaResetAt", { time: formatDateTime(billing.billingPeriodEnd, locale) }) : t("accounts.quotaResetUnknown")}</div>
            </TooltipContent>
          </Tooltip>
        ) : null}
      </div>
    </div>
  );
}

const visibleWebQuotaModes = ["auto", "fast", "expert", "heavy", "build"] as const;

const imagineQuotaModes = [
  { mode: "image_pro", labelKey: "imagineModeImagePro" as const },
  { mode: "image_edit", labelKey: "imagineModeImageEdit" as const },
  { mode: "video", labelKey: "imagineModeVideo" as const },
  { mode: "video_720p", labelKey: "imagineModeVideo720p" as const },
] as const;

function imagineWindowsOf(windows: WebQuotaWindow[]): WebQuotaWindow[] {
  const known: Set<string> = new Set(imagineQuotaModes.map((item) => item.mode));
  return windows.filter((window) => known.has(window.mode));
}

// Console chat, image and video all draw on one weekly included-usage pool
// measured in cents ($1.00/week on free accounts). The backend mirrors that
// pool into the three Console modes, so render it once as dollars.
export function ConsoleQuota({ windows, locale }: { windows: NonNullable<AccountDTO["quotaWindows"]>; locale: string }) {
  const { t } = useTranslation();
  const window = ["console", "console_image", "console_video"]
    .map((mode) => windows.find((item) => item.mode === mode))
    .find((item) => item !== undefined);
  if (!window) return <span className="text-xs text-muted-foreground">{t("accounts.quotaNotSynced")}</span>;
  const usedCents = Math.max(0, window.total - window.remaining);
  const percent = Math.max(0, Math.min(100, window.usagePercent));
  const exhausted = window.remaining <= 0;
  const dollars = (cents: number) => `$${formatNumber(cents / 100, locale, 2)}`;
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <button type="button" className="block w-full min-w-0 text-left font-normal">
          <div className="flex items-center justify-between gap-2 text-[11px]">
            <span className={cn("truncate", exhausted ? "text-amber-600 dark:text-amber-400" : "text-muted-foreground")}>{t("accounts.weeklyQuota")}</span>
            <span className="shrink-0 tabular-nums">{dollars(usedCents)}/{dollars(window.total)}</span>
          </div>
          <div className="mt-1.5 h-1.5 overflow-hidden rounded-full bg-muted"><div className={cn("h-full", exhausted ? "bg-amber-500" : "bg-primary")} style={{ width: `${percent}%` }} /></div>
        </button>
      </TooltipTrigger>
      <TooltipContent>
        <div>{t("accounts.consoleWeeklyUsage", { remaining: dollars(window.remaining), percent: formatNumber(percent, locale, 1) })}</div>
        <div className="text-muted-foreground">{window.resetAt ? t("accounts.quotaResetAt", { time: formatDateTime(window.resetAt, locale) }) : t("accounts.quotaResetUnknown")}</div>
      </TooltipContent>
    </Tooltip>
  );
}

export function WebQuota({ windows, locale, tier, modelQuotaBlocks }: { windows: NonNullable<AccountDTO["quotaWindows"]>; locale: string; tier?: AccountDTO["webTier"]; modelQuotaBlocks?: AccountDTO["modelQuotaBlocks"] }) {
  const { t } = useTranslation();
  const buildRiskBlock = modelQuotaBlocks?.find((block) => block.upstreamModel === "grok-chat-build" && block.reason === "console_risk_routed");
  const imageRiskBlock = modelQuotaBlocks?.find((block) => block.upstreamModel === "grok-imagine-image" && block.reason === "console_risk_routed");
  if (windows.length === 0 && !buildRiskBlock) return <span className="text-xs text-muted-foreground">{t("accounts.quotaNotSynced")}</span>;
  const windowsByMode = new Map(windows.map((window) => [window.mode, window]));
  const isPaidTier = tier === "super" || tier === "heavy";
  // Basic 账号在 /rest/media/imagine/quota_info 中返回的 imagePro/video720p
  // available=false、remainingQueries=0 表示套餐不含该付费产品，而非额度已耗尽冷却。
  // 仅当付费套餐或上游确实存在可用/有总额度的 Imagine 窗口时展示右侧 Imagine 栏。
  const imagineWindows = imagineWindowsOf(windows).filter(
    (window) => isPaidTier || window.remaining > 0 || window.total > 0,
  );
  const fastCoversLiteImage = !isPaidTier && !imagineWindows.some((window) => window.mode === "image_pro");
  const weekly = windowsByMode.get("weekly");

  const renderMode = (mode: (typeof visibleWebQuotaModes)[number], window: WebQuotaWindow, compact: boolean) => {
    if (mode === "build" && buildRiskBlock) {
      return (
        <WebQuotaMode
          key={mode}
          mode={formatWebQuotaMode(mode)}
          window={window}
          locale={locale}
          compact={compact}
          blockedLabel={t("accounts.webModeRiskBlocked")}
          note={t("accounts.webBuildRiskBlockedHint", { time: formatDateTime(buildRiskBlock.cooldownUntil, locale) })}
        />
      );
    }
    const isFastImage = fastCoversLiteImage && mode === "fast";
    if (isFastImage && imageRiskBlock) {
      return (
        <WebQuotaMode
          key={mode}
          mode={t("accounts.webQuotaModeFastNoImage")}
          window={window}
          locale={locale}
          compact={compact}
          recoveryProbe={window.remaining === 0}
          note={t("accounts.webFastImageRiskBlockedHint", { time: formatDateTime(imageRiskBlock.cooldownUntil, locale) })}
        />
      );
    }
    const label = isFastImage ? t("accounts.webQuotaModeFastImage") : formatWebQuotaMode(mode);
    return (
      <WebQuotaMode
        key={mode}
        mode={label}
        window={window}
        locale={locale}
        compact={compact}
        recoveryProbe={window.remaining === 0}
        note={isFastImage ? t("accounts.webModeFastImageHint") : undefined}
      />
    );
  };

  const mainBlock = (() => {
    if (weekly) return <WeeklyWebQuota window={weekly} locale={locale} t={t} />;
    // 只展示上游真实同步回来的模式窗口，不按套餐等级硬编码列。
    // 注意：Basic 账号的上游也会回报 expert/heavy 的默认数值，但并不可用；后端只同步
    // 账号可路由的模式（auto/fast/build，付费号另有 weekly），这里有什么就显示什么。
    const modes = visibleWebQuotaModes.filter((mode) => windowsByMode.has(mode) || (mode === "build" && Boolean(buildRiskBlock)));
    if (modes.length === 0) return <span className="text-xs text-muted-foreground">{t("accounts.quotaNotSynced")}</span>;
    const windowFor = (mode: (typeof visibleWebQuotaModes)[number]): WebQuotaWindow =>
      windowsByMode.get(mode) ?? { mode, remaining: 0, total: 0, usagePercent: 0, windowSeconds: 0, source: "default" };
    if (modes.length === 1) {
      return renderMode(modes[0], windowFor(modes[0]), false);
    }
    return (
      <div className="grid w-full min-w-0 divide-x divide-border/70" style={{ gridTemplateColumns: `repeat(${modes.length}, minmax(0, 1fr))` }}>
        {modes.map((mode) => renderMode(mode, windowFor(mode), true))}
      </div>
    );
  })();

  if (imagineWindows.length === 0) return mainBlock;
  return (
    <div className="grid w-full min-w-0 grid-cols-2 divide-x divide-border/70">
      <div className="min-w-0 pr-2">{mainBlock}</div>
      <div className="min-w-0 pl-2">
        <ImagineQuotaRow windows={imagineWindows} locale={locale} t={t} />
      </div>
    </div>
  );
}

type WebQuotaWindow = NonNullable<AccountDTO["quotaWindows"]>[number];

function imagineModeLabel(mode: string, t: TFunction): string {
  const entry = imagineQuotaModes.find((item) => item.mode === mode);
  return entry ? t(`accounts.${entry.labelKey}`) : mode;
}

function ImagineQuotaRow({ windows, locale, t }: { windows: WebQuotaWindow[]; locale: string; t: TFunction }) {
  const windowsByMode = new Map(windows.map((window) => [window.mode, window]));
  const columns = imagineQuotaModes.filter((item) => windowsByMode.has(item.mode));
  if (columns.length === 0) return null;
  return (
    <div className="grid w-full min-w-0 divide-x divide-border/70" style={{ gridTemplateColumns: `repeat(${columns.length}, minmax(0, 1fr))` }}>
      {columns.map(({ mode }) => {
        const window = windowsByMode.get(mode)!;
        const exhausted = window.remaining <= 0;
        const hasTotal = window.total > 0;
        const used = hasTotal ? Math.max(0, window.total - window.remaining) : 0;
        const percent = hasTotal ? Math.max(0, Math.min(100, used / window.total * 100)) : 0;
        const label = imagineModeLabel(mode, t);
        return (
          <Tooltip key={mode}>
            <TooltipTrigger asChild>
              <button type="button" className="block w-full min-w-0 px-2 text-left first:pl-0 last:pr-0">
                <div className="flex items-center justify-between gap-1 text-[11px]">
                  <span className={cn("truncate", exhausted ? "text-amber-600 dark:text-amber-400" : "text-muted-foreground")}>{label}</span>
                  {exhausted ? (
                    <span className="shrink-0 truncate text-amber-600 dark:text-amber-400">{t("accounts.imagineQuotaExhausted")}</span>
                  ) : hasTotal ? (
                    <span className="shrink-0 tabular-nums text-muted-foreground">{formatNumber(window.remaining, locale, 0)}/{formatNumber(window.total, locale, 0)}</span>
                  ) : (
                    <span className="shrink-0 tabular-nums text-muted-foreground">{formatNumber(window.remaining, locale, 0)}/-</span>
                  )}
                </div>
                <div className="mt-1.5 h-1.5 overflow-hidden rounded-full bg-muted">
                  {exhausted ? <div className="h-full w-full bg-amber-500" /> : hasTotal ? <div className="h-full bg-primary" style={{ width: `${percent}%` }} /> : null}
                </div>
              </button>
            </TooltipTrigger>
            <TooltipContent>
              <div>{exhausted ? t("accounts.imagineQuotaExhausted") : t("accounts.imagineQuotaRemaining", { remaining: formatNumber(window.remaining, locale, 0) })}</div>
              <div className="text-muted-foreground">{window.resetAt ? t("accounts.quotaResetAt", { time: formatDateTime(window.resetAt, locale) }) : t("accounts.quotaResetUnknown")}</div>
            </TooltipContent>
          </Tooltip>
        );
      })}
    </div>
  );
}

function WeeklyWebQuota({ window, locale, t }: { window: WebQuotaWindow; locale: string; t: TFunction }) {
  const usedPercent = Math.max(0, Math.min(100, window.usagePercent));
  const breakdown = (window.breakdown ?? []).filter((item) => item.usagePercent > 0);
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <button type="button" className="block w-full min-w-0 text-left">
          <div className="flex items-center justify-between gap-2 text-[11px]">
            {breakdown.length > 0 ? <div className="flex min-w-0 items-center gap-2.5 overflow-hidden text-muted-foreground">{breakdown.slice(0, 3).map((item) => <span key={item.productCode} className="flex shrink-0 items-center gap-1"><span className={cn("size-1.5 rounded-full", quotaProductColor(item.productCode))} /><span>{quotaProductLabel(item.productCode, t)}</span><span className="tabular-nums text-foreground">{formatNumber(item.usagePercent, locale, 1)}%</span></span>)}{breakdown.length > 3 ? <span className="shrink-0">+{breakdown.length - 3}</span> : null}</div> : <span className="truncate text-muted-foreground">{t("accounts.weeklyQuota")}</span>}
            <span className="shrink-0 tabular-nums">{formatNumber(usedPercent, locale, 1)}%</span>
          </div>
          <div className="mt-1.5 flex h-1.5 overflow-hidden rounded-full bg-muted">{breakdown.length > 0 ? breakdown.map((item) => <div key={item.productCode} className={cn("h-full shrink-0", quotaProductColor(item.productCode))} style={{ width: `${Math.max(0, Math.min(100, item.usagePercent))}%` }} />) : <div className="h-full bg-primary" style={{ width: `${usedPercent}%` }} />}</div>
        </button>
      </TooltipTrigger>
      <TooltipContent>
        <div>{t("accounts.webWeeklyQuotaUsage", { remaining: formatNumber(100 - usedPercent, locale, 1) })}</div>
        <div className="text-muted-foreground">{window.resetAt ? t("accounts.quotaResetAt", { time: formatDateTime(window.resetAt, locale) }) : t("accounts.quotaResetUnknown")}</div>
        {breakdown.length > 0 ? <div className="mt-2 grid gap-1 border-t pt-2">{breakdown.map((item) => <div key={item.productCode} className="flex items-center justify-between gap-4"><span className="flex items-center gap-1.5"><span className={cn("size-2 rounded-full", quotaProductColor(item.productCode))} />{quotaProductLabel(item.productCode, t)}</span><span className="tabular-nums">{formatNumber(item.usagePercent, locale, 1)}%</span></div>)}</div> : null}
      </TooltipContent>
    </Tooltip>
  );
}

function WebQuotaMode({ mode, window, locale, compact = false, recoveryProbe = false, blockedLabel, note }: { mode: string; window: WebQuotaWindow; locale: string; compact?: boolean; recoveryProbe?: boolean; blockedLabel?: string; note?: string }) {
  const { t } = useTranslation();
  const used = Math.max(0, window.total - window.remaining);
  const percent = window.total > 0 ? Math.max(0, Math.min(100, used / window.total * 100)) : 0;
  const blocked = Boolean(blockedLabel);
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <button type="button" className={cn("block w-full min-w-0 text-left", compact && "px-2 first:pl-0 last:pr-0")}>
          <div className="flex items-center justify-between gap-1 text-[11px]">
            <span className={cn("truncate", blocked ? "text-amber-600 dark:text-amber-400" : "text-muted-foreground")}>{mode}</span>
            {blocked ? (
              <span className="shrink-0 truncate text-amber-600 dark:text-amber-400">{blockedLabel}</span>
            ) : (
              <span className="shrink-0 tabular-nums">{formatNumber(used, locale, 0)}/{formatNumber(window.total, locale, 0)}</span>
            )}
          </div>
          <div className="mt-1.5 h-1.5 overflow-hidden rounded-full bg-muted">
            {blocked ? <div className="h-full w-full bg-amber-500" /> : <div className="h-full bg-primary" style={{ width: `${percent}%` }} />}
          </div>
        </button>
      </TooltipTrigger>
      <TooltipContent>
        <div>{blocked ? blockedLabel : t("accounts.webModeQuotaRemaining", { mode, remaining: formatNumber(window.remaining, locale, 0) })}</div>
        {note ? <div className="text-muted-foreground">{note}</div> : null}
        {!blocked ? <div className="text-muted-foreground">{window.resetAt ? recoveryProbe ? t("console.recoveryProbeAt", { time: formatDateTime(window.resetAt, locale) }) : t("accounts.quotaResetAt", { time: formatDateTime(window.resetAt, locale) }) : t("accounts.quotaResetUnknown")}</div> : null}
      </TooltipContent>
    </Tooltip>
  );
}

function formatWebQuotaMode(mode: string): string {
  return mode ? mode.charAt(0).toUpperCase() + mode.slice(1) : mode;
}

function quotaProductLabel(code: number, t: TFunction): string {
  const keys: Record<number, string> = { 0: "thirdParty", 1: "api", 2: "build", 3: "plugins", 4: "chat", 5: "imagine", 6: "voice" };
  const key = keys[code];
  return key ? t(`quotaProducts.${key}`) : t("quotaProducts.unknown", { code });
}

function quotaProductColor(code: number): string {
  const colors: Record<number, string> = { 0: "bg-quota-product-0", 1: "bg-quota-product-1", 2: "bg-quota-product-2", 3: "bg-quota-product-3", 4: "bg-quota-product-4", 5: "bg-quota-product-5", 6: "bg-quota-product-6" };
  return colors[code] ?? "bg-muted-foreground";
}
