// SPDX-License-Identifier: AGPL-3.0-only

import type { components } from '@/types/openapi.gen';

export type ContextUsage = components['schemas']['ContextUsage'];
export type ContextUsageRequest = components['schemas']['ContextUsageRequest'];
export type ContextUsageCategory =
  components['schemas']['ContextUsageCategory']['category'];
export type ContextUsageSection =
  components['schemas']['ContextUsagePromptSection']['section'];

/** Query key prefix that chat event handlers invalidate after a turn changes. */
export function contextUsageQueryKey(
  workspaceId: string,
  conversationId: string,
): readonly string[] {
  return ['context-usage', workspaceId, conversationId];
}

/** Bar colours from the design tokens. Every bar also has a text label. */
export const categoryColor: Record<ContextUsageCategory, string> = {
  system: 'bg-dark',
  tool_definitions: 'bg-hex-3',
  user_messages: 'bg-green',
  assistant_messages: 'bg-hex-2',
  tool_calls: 'bg-blue',
  tool_results: 'bg-hex-1',
  reasoning: 'bg-green-light',
  images: 'bg-mint-line',
  other: 'bg-line-strong',
};

/** Whole percent of part in total, 0 when the total is unknown. */
export function percentOf(part: number, total: number): number {
  if (!(total > 0) || !(part > 0)) return 0;
  return Math.round((part / total) * 100);
}

/** Meter state: the same 80 % warning threshold as budget meters. */
export function windowLevel(percent: number): 'ok' | 'warning' | 'full' {
  if (percent >= 100) return 'full';
  if (percent >= 80) return 'warning';
  return 'ok';
}

/**
 * Index of the selected request in the oldest-first timeline, or -1 when the
 * selection is not part of it.
 */
export function selectedIndex(usage: ContextUsage): number {
  const id = usage.selected?.requestId;
  if (!id) return -1;
  return usage.timeline.findIndex((entry) => entry.requestId === id);
}
