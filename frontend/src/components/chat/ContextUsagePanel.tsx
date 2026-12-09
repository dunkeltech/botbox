// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { ChevronLeft, ChevronRight, RefreshCw } from 'lucide-react';
import { useEffect, useId, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useFormatter, useTranslations } from 'next-intl';
import { Alert, Select } from '@/components/ui';
import { requestJson } from '@/lib/api-client';
import { resolveErrorKey } from '@/lib/errors';
import {
  categoryColor,
  contextUsageQueryKey,
  percentOf,
  selectedIndex,
  windowLevel,
  type ContextUsage,
  type ContextUsageRequest,
} from './contextUsage';

/** A bot whose context the panel can show. */
export interface ContextUsageBot {
  id: string;
  name: string;
}

export interface ContextUsagePanelProps {
  workspaceId: string;
  /** Undefined while the direct message is still being opened. */
  conversationId: string | undefined;
  /** Bots in this chat. A group offers a picker; a direct message has one. */
  bots: ContextUsageBot[];
  initialBotId?: string;
  /** Shows the thread's own CLI session instead of the main chat. */
  threadRootId?: string;
}

const TOOL_PREVIEW = 6;

/**
 * Shows how a bot's model context in a chat is used: the prompt size the
 * provider reported, an estimated breakdown by category, the sections bot.Box
 * adds per turn, and a timeline of recent model requests (ADR-0060).
 */
export function ContextUsagePanel({
  workspaceId,
  conversationId,
  bots,
  initialBotId,
  threadRootId,
}: ContextUsagePanelProps) {
  const t = useTranslations('chat.contextUsage');
  const tErrors = useTranslations('errors');
  const format = useFormatter();
  const headingId = useId();
  const fallbackBot = bots[0]?.id ?? '';
  const [botId, setBotId] = useState(initialBotId ?? fallbackBot);
  const [requestId, setRequestId] = useState<string | null>(null);
  const [showAllTools, setShowAllTools] = useState(false);

  useEffect(() => {
    if (initialBotId) setBotId(initialBotId);
  }, [initialBotId]);
  // A bot that left the chat falls back to the first remaining one.
  const activeBotId = bots.some((bot) => bot.id === botId)
    ? botId
    : fallbackBot;
  useEffect(() => {
    setRequestId(null);
    setShowAllTools(false);
  }, [activeBotId, conversationId, threadRootId]);

  const usage = useQuery({
    queryKey: [
      ...contextUsageQueryKey(workspaceId, conversationId ?? ''),
      activeBotId,
      threadRootId ?? '',
      requestId ?? '',
    ],
    enabled: Boolean(conversationId && activeBotId),
    queryFn: () => {
      const params = new URLSearchParams();
      if (threadRootId) params.set('threadRootId', threadRootId);
      if (requestId) params.set('requestId', requestId);
      const query = params.toString();
      return requestJson<ContextUsage>(
        `/api/workspaces/${workspaceId}/conversations/${conversationId}/bots/${activeBotId}/context-usage${query ? `?${query}` : ''}`,
      );
    },
  });

  const number = (value: number) => format.number(value);
  const data = usage.data;
  const selected = data?.selected;

  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-4">
      <div className="flex items-start justify-between gap-2">
        <div>
          <h2 id={headingId} className="text-[18px] font-black text-ink">
            {t('title')}
          </h2>
          <p className="text-[13px] leading-[1.5] text-muted">
            {threadRootId ? t('threadScope') : t('chatScope')}
          </p>
        </div>
        <button
          type="button"
          aria-label={t('refresh')}
          onClick={() => void usage.refetch()}
          disabled={!conversationId || usage.isFetching}
          className="grid h-11 w-11 shrink-0 place-items-center rounded-sm border border-line bg-paper text-ink-2 transition duration-150 hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green disabled:cursor-not-allowed disabled:opacity-70"
        >
          <RefreshCw
            className={`h-4 w-4 ${usage.isFetching ? 'animate-spin' : ''}`}
            aria-hidden="true"
          />
        </button>
      </div>

      {bots.length > 1 ? (
        <Select
          label={t('bot')}
          value={activeBotId}
          onChange={(event) => setBotId(event.target.value)}
        >
          {bots.map((bot) => (
            <option key={bot.id} value={bot.id}>
              {bot.name}
            </option>
          ))}
        </Select>
      ) : null}

      {!conversationId || usage.isPending ? (
        <p className="text-[14px] text-muted" role="status">
          {t('loading')}
        </p>
      ) : usage.isError ? (
        <Alert tone="warning" title={t('errorTitle')}>
          {tErrors(resolveErrorKey(usage.error))}
        </Alert>
      ) : !selected ? (
        <p className="rounded-md border border-line bg-paper p-4 text-[14px] leading-[1.5] text-ink-2">
          {t('empty')}
        </p>
      ) : (
        <>
          <ContextMeter usage={data} request={selected} number={number} />
          <Navigator
            usage={data}
            onSelect={(id) => setRequestId(id)}
            number={number}
          />
          <Categories request={selected} number={number} />
          <PromptSections request={selected} number={number} />
          <Tools
            request={selected}
            number={number}
            showAll={showAllTools}
            onToggle={() => setShowAllTools((value) => !value)}
          />
          <ToolResults request={selected} number={number} />
        </>
      )}

      <p className="text-[13px] leading-[1.5] text-muted">{t('footnote')}</p>
    </section>
  );
}

type NumberFormat = (value: number) => string;

function ContextMeter({
  usage,
  request,
  number,
}: {
  usage: ContextUsage;
  request: ContextUsageRequest;
  number: NumberFormat;
}) {
  const t = useTranslations('chat.contextUsage');
  const contextWindow = usage.contextWindow;
  const percent = contextWindow
    ? percentOf(request.inputTokens, contextWindow)
    : 0;
  const level = windowLevel(percent);
  const warn = level !== 'ok';
  const uncached = Math.max(
    0,
    request.inputTokens - request.cacheReadTokens - request.cacheWriteTokens,
  );
  return (
    <div className="rounded-md border border-line bg-paper p-4">
      <p className="text-[12px] font-bold uppercase tracking-[0.06em] text-muted">
        {t('inUse')}
      </p>
      <p className="mt-1 flex items-baseline gap-1.5">
        <span className="font-mono text-[32px] font-black leading-none text-ink">
          {request.usageKnown ? number(request.inputTokens) : '—'}
        </span>
        <span className="text-[18px] text-muted">{t('tokens')}</span>
      </p>
      {contextWindow && request.usageKnown ? (
        <>
          <div
            role="progressbar"
            aria-label={t('windowLabel')}
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={Math.min(100, percent)}
            aria-valuetext={t('windowValue', {
              used: number(request.inputTokens),
              window: number(contextWindow),
              percent,
            })}
            className={`relative mt-3 h-2 w-full overflow-hidden rounded-pill bg-line ${
              level === 'full' ? 'ring-1 ring-dashed ring-amber-line' : ''
            }`}
          >
            <div
              className={`h-full rounded-pill ${warn ? 'bg-amber' : 'bg-green'}`}
              style={{ width: `${Math.min(100, percent)}%` }}
            />
            <span
              aria-hidden="true"
              className="pointer-events-none absolute inset-y-0 left-[80%] w-[1.5px] bg-amber/70"
            />
          </div>
          <p
            className={`mt-1.5 font-mono text-[12px] ${warn ? 'font-bold text-amber' : 'text-muted'}`}
          >
            {t('windowValue', {
              used: number(request.inputTokens),
              window: number(contextWindow),
              percent,
            })}
          </p>
          {warn ? (
            <p className="mt-1 text-[13px] font-bold leading-[1.5] text-amber">
              {t('windowWarning')}
            </p>
          ) : null}
        </>
      ) : (
        <p className="mt-1.5 text-[13px] text-muted">
          {request.usageKnown ? t('windowUnknown') : t('usageUnknown')}
        </p>
      )}
      {request.usageKnown ? (
        <dl className="mt-3 grid grid-cols-3 gap-2 text-[12px]">
          {(
            [
              ['cacheRead', request.cacheReadTokens],
              ['cacheWrite', request.cacheWriteTokens],
              ['uncached', uncached],
            ] as const
          ).map(([key, value]) => (
            <div key={key}>
              <dt className="text-muted">{t(key)}</dt>
              <dd className="font-mono font-bold text-ink">{number(value)}</dd>
            </div>
          ))}
        </dl>
      ) : null}
      <p className="mt-3 font-mono text-[12px] text-muted">
        {t('requestMeta', {
          model: request.model,
          messages: request.messageCount,
          output: number(request.outputTokens),
        })}
      </p>
      {request.providerState ? (
        <p className="mt-2 text-[13px] leading-[1.5] text-ink-2">
          {t('providerState')}
        </p>
      ) : null}
    </div>
  );
}

function Navigator({
  usage,
  onSelect,
  number,
}: {
  usage: ContextUsage;
  onSelect: (requestId: string | null) => void;
  number: NumberFormat;
}) {
  const t = useTranslations('chat.contextUsage');
  const format = useFormatter();
  const timeline = usage.timeline;
  const index = selectedIndex(usage);
  const max = Math.max(1, ...timeline.map((entry) => entry.inputTokens));
  const step = (offset: number) => {
    const next = timeline[index + offset];
    if (next) onSelect(next.requestId);
  };
  const current = timeline[index];
  return (
    <div className="flex flex-col gap-2">
      <h3 className="text-[14px] font-black text-ink">{t('timeline')}</h3>
      <div
        role="img"
        aria-label={t('timelineSummary', {
          count: timeline.length,
          latest: number(timeline.at(-1)?.inputTokens ?? 0),
        })}
        className="flex h-16 items-end gap-px rounded-sm border border-line bg-paper px-1 pt-1"
      >
        {timeline.map((entry, position) => {
          const newTurn =
            position > 0 && timeline[position - 1]?.turnId !== entry.turnId;
          const active = position === index;
          return (
            <span
              key={entry.requestId}
              aria-hidden="true"
              className={`min-w-[2px] max-w-[12px] flex-1 rounded-t-[2px] ${newTurn ? 'ml-[3px]' : ''} ${
                active
                  ? 'bg-dark'
                  : entry.primary
                    ? 'bg-hex-2'
                    : 'bg-line-strong'
              }`}
              style={{
                height: `${Math.max(4, Math.round((entry.inputTokens / max) * 100))}%`,
              }}
            />
          );
        })}
      </div>
      <div className="flex items-center gap-2">
        <button
          type="button"
          aria-label={t('previous')}
          disabled={index <= 0}
          onClick={() => step(-1)}
          className="grid h-11 w-11 place-items-center rounded-sm border border-line bg-paper text-ink-2 hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green disabled:cursor-not-allowed disabled:opacity-50"
        >
          <ChevronLeft className="h-4 w-4" aria-hidden="true" />
        </button>
        <p
          className="min-w-0 flex-1 text-center text-[13px] text-ink-2"
          aria-live="polite"
        >
          {current
            ? t('position', {
                index: index + 1,
                count: timeline.length,
                time: format.dateTime(new Date(current.createdAt), {
                  hour: '2-digit',
                  minute: '2-digit',
                }),
              })
            : null}
          {current && !current.primary ? ` · ${t('sideCall')}` : ''}
        </p>
        <button
          type="button"
          aria-label={t('next')}
          disabled={index < 0 || index >= timeline.length - 1}
          onClick={() => step(1)}
          className="grid h-11 w-11 place-items-center rounded-sm border border-line bg-paper text-ink-2 hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green disabled:cursor-not-allowed disabled:opacity-50"
        >
          <ChevronRight className="h-4 w-4" aria-hidden="true" />
        </button>
      </div>
      <button
        type="button"
        onClick={() => onSelect(null)}
        className="min-h-[44px] self-start text-[13px] font-bold text-green-600 hover:underline focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
      >
        {t('latest')}
      </button>
    </div>
  );
}

function Categories({
  request,
  number,
}: {
  request: ContextUsageRequest;
  number: NumberFormat;
}) {
  const t = useTranslations('chat.contextUsage');
  const total = request.categories.reduce((sum, row) => sum + row.tokens, 0);
  return (
    <div className="flex flex-col gap-2">
      <h3 className="text-[14px] font-black text-ink">{t('breakdown')}</h3>
      {request.estimated ? (
        <p className="text-[13px] leading-[1.5] text-amber">{t('estimated')}</p>
      ) : null}
      {request.categories.length === 0 ? (
        <p className="text-[13px] text-muted">{t('noBreakdown')}</p>
      ) : (
        <ul className="flex flex-col gap-2.5">
          {request.categories.map((row) => {
            const percent = percentOf(row.tokens, total);
            return (
              <li key={row.category} className="flex flex-col gap-1">
                <div className="flex items-baseline justify-between gap-2 text-[13px]">
                  <span className="font-bold text-ink">
                    {t(`category.${row.category}`)}
                  </span>
                  <span className="font-mono text-ink-2">
                    {t('tokensPercent', {
                      tokens: number(row.tokens),
                      percent,
                    })}
                  </span>
                </div>
                <div className="h-1.5 w-full overflow-hidden rounded-pill bg-line">
                  <div
                    className={`h-full rounded-pill ${categoryColor[row.category]}`}
                    style={{ width: `${percent}%` }}
                  />
                </div>
              </li>
            );
          })}
        </ul>
      )}
      {request.images.count > 0 ? (
        <p className="text-[13px] leading-[1.5] text-muted">
          {t('images', {
            count: request.images.count,
            unestimated: request.images.unestimated,
          })}
        </p>
      ) : null}
    </div>
  );
}

function PromptSections({
  request,
  number,
}: {
  request: ContextUsageRequest;
  number: NumberFormat;
}) {
  const t = useTranslations('chat.contextUsage');
  if (request.promptSections.length === 0) return null;
  const total = request.promptSections.reduce(
    (sum, row) => sum + row.tokens,
    0,
  );
  return (
    <div className="flex flex-col gap-2">
      <h3 className="text-[14px] font-black text-ink">{t('sections')}</h3>
      <p className="text-[13px] leading-[1.5] text-muted">
        {request.resumed ? t('sectionsResumed') : t('sectionsFresh')}
      </p>
      <ul className="flex flex-col divide-y divide-line rounded-sm border border-line bg-paper">
        {request.promptSections.map((row) => (
          <li
            key={row.section}
            className="flex items-baseline justify-between gap-2 px-3 py-2 text-[13px]"
          >
            <span className="text-ink">{t(`section.${row.section}`)}</span>
            <span className="font-mono text-ink-2">{number(row.tokens)}</span>
          </li>
        ))}
        <li className="flex items-baseline justify-between gap-2 bg-paper-2 px-3 py-2 text-[13px] font-bold">
          <span className="text-ink">{t('sectionsTotal')}</span>
          <span className="font-mono text-ink">{number(total)}</span>
        </li>
      </ul>
    </div>
  );
}

function Tools({
  request,
  number,
  showAll,
  onToggle,
}: {
  request: ContextUsageRequest;
  number: NumberFormat;
  showAll: boolean;
  onToggle: () => void;
}) {
  const t = useTranslations('chat.contextUsage');
  const listId = useId();
  if (request.tools.length === 0) return null;
  const visible = showAll
    ? request.tools
    : request.tools.slice(0, TOOL_PREVIEW);
  const hidden = request.tools.length - TOOL_PREVIEW;
  return (
    <div className="flex flex-col gap-2">
      <h3 className="text-[14px] font-black text-ink">
        {t('tools', { count: request.toolCount })}
      </h3>
      <ul id={listId} className="flex flex-col gap-1">
        {visible.map((tool, position) => (
          <li
            key={`${tool.name}-${position}`}
            className="flex items-baseline justify-between gap-2 text-[13px]"
          >
            <span className="min-w-0 truncate font-mono text-ink">
              {tool.name || t('unknownTool')}
            </span>
            <span className="shrink-0 font-mono text-ink-2">
              {number(tool.tokens)}
            </span>
          </li>
        ))}
      </ul>
      {request.toolsOmitted > 0 && showAll ? (
        <p className="text-[13px] text-muted">
          {t('toolsOmitted', { count: request.toolsOmitted })}
        </p>
      ) : null}
      {hidden > 0 ? (
        <button
          type="button"
          aria-expanded={showAll}
          aria-controls={listId}
          onClick={onToggle}
          className="min-h-[44px] self-start text-[13px] font-bold text-green-600 hover:underline focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
        >
          {showAll ? t('showFewer') : t('showAll', { count: hidden })}
        </button>
      ) : null}
    </div>
  );
}

function ToolResults({
  request,
  number,
}: {
  request: ContextUsageRequest;
  number: NumberFormat;
}) {
  const t = useTranslations('chat.contextUsage');
  if (request.toolResults.length === 0) return null;
  return (
    <div className="flex flex-col gap-2">
      <h3 className="text-[14px] font-black text-ink">{t('toolResults')}</h3>
      <ul className="flex flex-col gap-1">
        {request.toolResults.map((result, position) => (
          <li
            key={`${result.name}-${position}`}
            className="flex items-baseline justify-between gap-2 text-[13px]"
          >
            <span className="min-w-0 truncate">
              <span className="font-mono text-ink">
                {result.name || t('unknownTool')}
              </span>{' '}
              <span className="text-muted">
                {t('resultCount', {
                  count: result.count,
                  images: result.images,
                })}
              </span>
            </span>
            <span className="shrink-0 font-mono text-ink-2">
              {number(result.tokens)}
            </span>
          </li>
        ))}
      </ul>
      {request.toolResultsOmitted > 0 ? (
        <p className="text-[13px] text-muted">
          {t('toolResultsOmitted', { count: request.toolResultsOmitted })}
        </p>
      ) : null}
    </div>
  );
}
