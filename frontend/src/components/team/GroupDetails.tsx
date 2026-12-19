// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { Gauge } from 'lucide-react';
import Link from 'next/link';
import type { ReactNode } from 'react';
import { useTranslations } from 'next-intl';
import { Alert, BotAvatar } from '@/components/ui';
import type { Bot, BotStatus } from '@/types/api';
import type { components } from '@/types/openapi.gen';
import { initials } from '@/components/team/text';
import { TalkSwitch } from '@/components/team/TalkSwitch';
import { BotRoleDescription } from '@/components/team/BotRoleDescription';
import { AskBeforeEditor } from '@/components/team/AskBeforeEditor';

type Group = components['schemas']['Group'];
type AskBefore = components['schemas']['AskBeforeRule'];
type Policy = Group['answerPolicy'];
type SandboxHTTPGrant = components['schemas']['SandboxHTTPGrant'];
type Approval = components['schemas']['Approval'];

const PRESET_TURNS = [10, 20, 50];
const PRESET_HANDOFFS = [3, 6, 10, 20];

function statusKey(
  status: BotStatus,
): 'statusWorking' | 'statusThinking' | 'statusIdle' | 'statusStopped' {
  if (status === 'action') return 'statusWorking';
  if (status === 'thinking') return 'statusThinking';
  if (status === 'stopped') return 'statusStopped';
  return 'statusIdle';
}

function moodFor(
  status: BotStatus,
): 'action' | 'thinking' | 'idle' | 'offline' {
  if (status === 'action') return 'action';
  if (status === 'thinking') return 'thinking';
  if (status === 'stopped') return 'offline';
  return 'idle';
}

function policyText(
  policy: Policy,
  t: (key: 'policyMentioned' | 'policyLead' | 'policyRound') => string,
): string {
  if (policy === 'lead_first') return t('policyLead');
  if (policy === 'round_robin') return t('policyRound');
  return t('policyMentioned');
}

/** Group goal, members, and the settings a member can change. */
export function GroupDetails({
  group,
  bots,
  canEdit,
  canManageSandbox = false,
  sandboxGrants = [],
  sandboxApprovals = [],
  renderSessionReset,
  onShowContextUsage,
  error,
  onPatch,
}: {
  group: Group;
  bots: Bot[];
  canEdit: boolean;
  canManageSandbox?: boolean;
  sandboxGrants?: SandboxHTTPGrant[];
  sandboxApprovals?: Approval[];
  renderSessionReset?: (botId: string) => ReactNode;
  /** Opens the context usage view for one bot of the group. */
  onShowContextUsage?: (botId: string) => void;
  error: string | null;
  onPatch: (patch: {
    botTalk?: boolean;
    turnLimit?: number;
    handoffLimit?: number;
    answerPolicy?: Policy;
    askBefore?: AskBefore[];
  }) => void;
}) {
  const t = useTranslations('team');
  const tChat = useTranslations('chat');
  const tFleet = useTranslations('fleet');
  const turnOptions = PRESET_TURNS.includes(group.turnLimit)
    ? PRESET_TURNS
    : [...PRESET_TURNS, group.turnLimit].sort((a, b) => a - b);
  const handoffNumericOptions =
    group.handoffLimit === 0 || PRESET_HANDOFFS.includes(group.handoffLimit)
      ? PRESET_HANDOFFS
      : [...PRESET_HANDOFFS, group.handoffLimit].sort((a, b) => a - b);
  const handoffOptions = [...handoffNumericOptions, 0];
  const botMembers = group.members.filter((member) => member.type === 'bot');
  const groupBotIds = new Set(botMembers.map((member) => member.id));
  const relevantGrants = sandboxGrants.filter(
    (grant) =>
      groupBotIds.has(grant.sourceBotId) &&
      groupBotIds.has(grant.destinationBotId),
  );
  const relevantPending = sandboxApprovals.filter(
    (item) =>
      item.kind === 'sandbox_http' &&
      item.status === 'pending' &&
      item.conversationId === group.id,
  );

  return (
    <div className="flex flex-col gap-5">
      <section className="flex flex-col gap-1.5">
        <h2 className="text-[12px] font-bold uppercase tracking-[0.08em] text-muted">
          {t('goal')}
        </h2>
        <p className="text-[15px]">{group.goal.trim() || t('noGoal')}</p>
      </section>

      <section className="flex flex-col gap-2">
        <h2 className="text-[12px] font-bold uppercase tracking-[0.08em] text-muted">
          {t('members')}
        </h2>
        <ul className="flex flex-col gap-2">
          {group.members.map((member) => {
            const bot = bots.find((row) => row.id === member.id);
            const name =
              member.name?.trim() ||
              (member.type === 'bot' ? t('bot') : t('human'));
            const line =
              member.id === group.leadBotId
                ? t('lead')
                : member.roleText.trim() ||
                  (member.type === 'bot' ? t('bot') : t('human'));
            const humanRole =
              member.type === 'user' ? member.roleDescription?.trim() : '';
            return (
              <li key={member.id} className="flex items-start gap-2.5">
                {member.type === 'bot' ? (
                  <BotAvatar
                    seed={bot?.avatarSeed || member.id}
                    mood={bot ? moodFor(bot.status) : 'idle'}
                    size={34}
                    showStatusDot={Boolean(bot)}
                    warningBadgeLabel={
                      bot && (bot.unresolvedUsageCount ?? 0) > 0
                        ? tFleet('unresolvedUsageBadge', {
                            count: bot.unresolvedUsageCount ?? 0,
                          })
                        : undefined
                    }
                    decorative
                  />
                ) : (
                  <span className="grid h-9 w-9 shrink-0 place-items-center rounded-sm bg-hex-2 text-[12px] font-black text-paper">
                    {initials(name)}
                  </span>
                )}
                <div className="min-w-0 flex-1">
                  <span className="block font-black">{name}</span>
                  <span className="block text-[13px] text-muted">
                    {line}
                    {bot ? ` · ${t(statusKey(bot.status))}` : ''}
                  </span>
                  {humanRole ? (
                    <div className="mt-1">
                      <BotRoleDescription
                        key={`${member.id}:${humanRole}`}
                        content={humanRole}
                        label={t('humanRoleLabel')}
                      />
                    </div>
                  ) : null}
                  {member.type === 'bot' && onShowContextUsage ? (
                    <button
                      type="button"
                      aria-label={tChat('contextUsage.openFor', { name })}
                      onClick={() => onShowContextUsage(member.id)}
                      className="mt-1 inline-flex min-h-[44px] items-center gap-1.5 text-[13px] font-bold text-green-600 hover:underline focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                    >
                      <Gauge className="h-4 w-4" aria-hidden="true" />
                      {tChat('contextUsage.open')}
                    </button>
                  ) : null}
                  {member.type === 'bot'
                    ? renderSessionReset?.(member.id)
                    : null}
                </div>
              </li>
            );
          })}
        </ul>
      </section>

      <section className="flex flex-col gap-3">
        <h2 className="text-[12px] font-bold uppercase tracking-[0.08em] text-muted">
          {t('howBotsTalk')}
        </h2>
        {canEdit ? (
          <TalkSwitch
            checked={group.botTalk}
            label={t('botsMention')}
            onToggle={() => onPatch({ botTalk: !group.botTalk })}
            className="justify-between"
          />
        ) : (
          <p className="text-[14px] font-bold">
            {group.botTalk ? t('botTalkOn') : t('botTalkOff')}
          </p>
        )}
        {canEdit ? (
          <label className="flex flex-col gap-1.5 text-[14px] font-bold">
            {t('turnLimit')}
            <select
              className="min-h-11 rounded-sm border-[1.5px] border-line-strong bg-paper px-3 text-[15px] font-normal focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
              value={String(group.turnLimit)}
              onChange={(event) =>
                onPatch({ turnLimit: Number(event.target.value) })
              }
            >
              {turnOptions.map((count) => (
                <option key={count} value={count}>
                  {t('turns', { count })}
                </option>
              ))}
            </select>
          </label>
        ) : (
          <p className="text-[14px]">
            <span className="font-bold">{t('turnLimit')}</span>
            {` · ${t('turns', { count: group.turnLimit })}`}
          </p>
        )}
        {canEdit ? (
          <label className="flex flex-col gap-1.5 text-[14px] font-bold">
            {t('handoffLimit')}
            <select
              className="min-h-11 rounded-sm border-[1.5px] border-line-strong bg-paper px-3 text-[15px] font-normal focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
              value={String(group.handoffLimit)}
              onChange={(event) =>
                onPatch({ handoffLimit: Number(event.target.value) })
              }
            >
              {handoffOptions.map((count) => (
                <option key={count} value={count}>
                  {count === 0 ? t('handoffsOff') : t('handoffs', { count })}
                </option>
              ))}
            </select>
          </label>
        ) : (
          <p className="text-[14px]">
            <span className="font-bold">{t('handoffLimit')}</span>
            {` · ${group.handoffLimit === 0 ? t('handoffsOff') : t('handoffs', { count: group.handoffLimit })}`}
          </p>
        )}
        {canEdit ? (
          <label className="flex flex-col gap-1.5 text-[14px] font-bold">
            {t('whoAnswers')}
            <select
              className="min-h-11 rounded-sm border-[1.5px] border-line-strong bg-paper px-3 text-[15px] font-normal focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
              value={group.answerPolicy}
              onChange={(event) =>
                onPatch({ answerPolicy: event.target.value as Policy })
              }
            >
              <option value="mentioned_else_lead">
                {t('policyMentioned')}
              </option>
              <option value="lead_first">{t('policyLead')}</option>
              <option value="round_robin">{t('policyRound')}</option>
            </select>
          </label>
        ) : (
          <p className="text-[14px]">
            <span className="font-bold">{t('whoAnswers')}</span>
            {` · ${policyText(group.answerPolicy, t)}`}
          </p>
        )}
        <AskBeforeEditor
          value={group.askBefore}
          onChange={(next) => onPatch({ askBefore: next })}
          allowRaiseBudget
          canEdit={canEdit}
          hint={canEdit ? t('askBeforeHint') : undefined}
        />
        {error ? <Alert tone="warning">{error}</Alert> : null}
      </section>

      <section className="flex flex-col gap-2">
        <h2 className="text-[12px] font-bold uppercase tracking-[0.08em] text-muted">
          {t('computers')}
        </h2>
        <ul className="flex flex-col gap-2">
          {botMembers.map((member) => {
            const bot = bots.find((row) => row.id === member.id);
            const name = member.name?.trim() || bot?.name || t('bot');
            return (
              <li key={member.id}>
                <Link
                  href={`/bots/${member.id}`}
                  className="flex min-h-11 items-center gap-2 rounded-sm border border-line bg-paper px-3 text-[14px] focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                >
                  <span className="font-black">{name}</span>
                  <span className="text-green-600">{t('openComputer')}</span>
                </Link>
              </li>
            );
          })}
        </ul>
      </section>

      {relevantPending.length > 0 || relevantGrants.length > 0 ? (
        <section className="flex flex-col gap-2">
          <h2 className="text-[12px] font-bold uppercase tracking-[0.08em] text-muted">
            {t('sandboxAccessSection')}
          </h2>
          <div className="flex flex-col gap-2 rounded-md border border-line bg-paper p-3">
            {relevantPending.map((item) => {
              const sourceBot = bots.find((b) => b.id === item.botId);
              return (
                <div
                  key={item.id}
                  className="flex items-center justify-between gap-2 text-[13px]"
                >
                  <span className="min-w-0 truncate font-mono text-ink">
                    {t('sandboxRouteSummary', {
                      source: sourceBot?.name || t('bot'),
                      destination: item.destinationBotName || t('bot'),
                      port: item.destinationPort ?? 0,
                    })}
                  </span>
                  <span className="shrink-0 rounded-pill border border-amber-line bg-amber-tint px-2 py-0.5 text-[11px] font-bold text-amber">
                    {t('sandboxPendingBadge')}
                  </span>
                </div>
              );
            })}
            {relevantGrants.map((grant) => (
              <div
                key={grant.id}
                className="flex items-center justify-between gap-2 text-[13px]"
              >
                <span className="min-w-0 truncate font-mono text-ink">
                  {t('sandboxRouteSummary', {
                    source: grant.sourceBotName,
                    destination: grant.destinationBotName,
                    port: grant.destinationPort,
                  })}
                </span>
                <span className="shrink-0 rounded-pill border border-mint-line bg-mint-soft px-2 py-0.5 text-[11px] font-bold text-green-600">
                  {t('sandboxActiveBadge')}
                </span>
              </div>
            ))}
            {canManageSandbox ? (
              <Link
                href="/settings/sandbox-access"
                className="mt-1 inline-flex min-h-[36px] items-center text-[13px] font-bold text-green-600 hover:underline focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
              >
                {t('sandboxManageLink')} →
              </Link>
            ) : null}
          </div>
        </section>
      ) : null}
    </div>
  );
}

/** Direct-message details: the bot computer and the groups that include it. */
export function DirectDetails({
  bot,
  groups,
  canCreate,
  canEditAskBefore = false,
  askBeforeError = null,
  onUpdateAskBefore,
  onOpenGroup,
  onNewGroup,
}: {
  bot: Bot;
  groups: Group[];
  canCreate: boolean;
  canEditAskBefore?: boolean;
  askBeforeError?: string | null;
  onUpdateAskBefore?: (askBefore: AskBefore[]) => void;
  onOpenGroup: (groupId: string) => void;
  onNewGroup: () => void;
}) {
  const t = useTranslations('team');
  const tFleet = useTranslations('fleet');
  const mine = groups.filter((group) =>
    group.members.some(
      (member) => member.type === 'bot' && member.id === bot.id,
    ),
  );
  const brain = [bot.llmProvider, bot.llmModel].filter(Boolean).join(' · ');
  return (
    <div className="flex flex-col gap-5">
      <section className="flex flex-col items-start gap-2">
        <BotAvatar
          seed={bot.avatarSeed}
          mood={moodFor(bot.status)}
          size={72}
          showStatusDot
          warningBadgeLabel={
            (bot.unresolvedUsageCount ?? 0) > 0
              ? tFleet('unresolvedUsageBadge', {
                  count: bot.unresolvedUsageCount ?? 0,
                })
              : undefined
          }
        />
        <h2 className="text-[22px] font-black">{bot.name}</h2>
        <p className="text-[14px] font-bold">{t(statusKey(bot.status))}</p>
        {bot.description?.trim() ? (
          <BotRoleDescription
            key={`${bot.id}:${bot.description}`}
            content={bot.description}
          />
        ) : null}
        <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-[14px]">
          <dt className="font-bold text-muted">{t('brain')}</dt>
          <dd className="break-all font-mono text-[12px]">
            {brain || t('notSet')}
          </dd>
        </dl>
        <div className="flex flex-wrap gap-2">
          <Link
            href={`/bots/${bot.id}`}
            className="inline-flex min-h-11 items-center rounded-sm bg-green-600 px-4 font-bold text-paper focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
          >
            {t('openComputer')}
          </Link>
          <Link
            href={`/bots/${bot.id}/settings`}
            className="inline-flex min-h-11 items-center rounded-sm border-[1.5px] border-line bg-paper px-4 font-bold text-green-600 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
          >
            {t('botSettings')}
          </Link>
        </div>
      </section>
      <section className="flex flex-col gap-2">
        <AskBeforeEditor
          value={bot.askBefore ?? []}
          onChange={(next) => onUpdateAskBefore?.(next)}
          allowRaiseBudget={false}
          canEdit={Boolean(canEditAskBefore && onUpdateAskBefore)}
          hint={
            canEditAskBefore ? t('askBeforeBotHint') : t('askBeforeReadOnly')
          }
        />
        {askBeforeError ? <Alert tone="warning">{askBeforeError}</Alert> : null}
      </section>
      <section className="flex flex-col gap-2">
        <h2 className="text-[12px] font-bold uppercase tracking-[0.08em] text-muted">
          {t('dmGroups')}
        </h2>
        {mine.length === 0 ? (
          <p className="text-[14px] text-muted">{t('dmNoGroups')}</p>
        ) : (
          <ul className="flex flex-col gap-2">
            {mine.map((group) => (
              <li key={group.id}>
                <button
                  type="button"
                  onClick={() => onOpenGroup(group.id)}
                  className="flex min-h-11 w-full items-center gap-2 rounded-sm border border-line bg-paper px-3 text-left text-[14px] font-bold focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                >
                  <span aria-hidden="true" className="text-muted">
                    #
                  </span>
                  {group.name}
                </button>
              </li>
            ))}
          </ul>
        )}
        {canCreate ? (
          <button
            type="button"
            onClick={onNewGroup}
            className="inline-flex min-h-11 items-center self-start rounded-sm border-[1.5px] border-line bg-paper px-3 text-[14px] font-bold text-green-600 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
          >
            {t('newGroupWith', { name: bot.name })}
          </button>
        ) : null}
      </section>
    </div>
  );
}
