// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { Eye } from 'lucide-react';
import { useLocale, useTranslations } from 'next-intl';

import { formatTimeLabel } from '@/components/chat/chatDate';
import { initials } from '@/components/team/text';
import { BotAvatar } from '@/components/ui';
import type { components } from '@/types/openapi.gen';

type Message = components['schemas']['ChatMessage'];
type ReplySender = components['schemas']['ThreadReplySender'];
type ActivityStatus = components['schemas']['ThreadActivity']['status'];

/** How a conversation names the people and bots that appear in its threads. */
export interface ThreadPeople {
  /** Display name and avatar seed for a reply sender. Bots resolve by ID only. */
  sender: (sender: ReplySender) => { name: string; avatarSeed?: string };
  /** Display name of a bot in this conversation. */
  botName: (botId: string) => string;
  /** Avatar seed of a bot in this conversation. */
  botAvatarSeed: (botId: string) => string;
  /** The bot that receives each human reply to this message, if any. */
  follower: (message: Message) => string | undefined;
}

const activityKey: Record<
  ActivityStatus,
  'thinking' | 'botQueued' | 'botWaitingSecret'
> = {
  running: 'thinking',
  queued: 'botQueued',
  waiting_secret: 'botWaitingSecret',
};

/**
 * Reply count under a thread root. It names the newest repliers, the bot that
 * follows the thread and whether that bot is answering right now, and it
 * reopens the same thread.
 */
export function ThreadSummaryButton({
  message,
  people,
  open,
  align = 'start',
  onOpen,
}: {
  message: Message;
  people: ThreadPeople;
  open: boolean;
  align?: 'start' | 'end';
  onOpen: (trigger: HTMLButtonElement) => void;
}) {
  const t = useTranslations('chat.thread');
  const chat = useTranslations('chat');
  const locale = useLocale();
  const count = message.replyCount ?? 0;
  const activity = message.threadActivity;
  if (count === 0 && !activity) return null;
  const senders = message.replySenders ?? [];
  const follower = people.follower(message);
  const lastReply = message.lastReplyAt
    ? formatTimeLabel(message.lastReplyAt, locale)
    : '';

  return (
    <button
      type="button"
      aria-expanded={open}
      onClick={(event) => onOpen(event.currentTarget)}
      className={`inline-flex min-h-11 max-w-full flex-wrap items-center gap-x-2.5 gap-y-1 rounded-sm border bg-paper py-1 pl-1.5 pr-3 text-left text-[14px] text-ink transition-colors duration-150 hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green ${
        open ? 'border-green' : 'border-line'
      } ${align === 'end' ? 'self-end' : 'self-start'}`}
    >
      {senders.length > 0 ? (
        <span aria-hidden="true" className="flex items-center">
          {senders.map((sender, index) => {
            const who = people.sender(sender);
            return (
              <span
                key={(sender.senderBotId ?? sender.senderUserId ?? '') + index}
                className={`flex rounded-xs ring-2 ring-paper ${index > 0 ? '-ml-1' : ''}`}
              >
                {sender.senderType === 'bot' ? (
                  <BotAvatar
                    seed={who.avatarSeed ?? sender.senderBotId ?? ''}
                    size={24}
                    decorative
                  />
                ) : (
                  <span className="grid h-6 w-6 place-items-center rounded-xs bg-dark text-[10px] font-black text-paper">
                    {initials(who.name)}
                  </span>
                )}
              </span>
            );
          })}
        </span>
      ) : null}
      <span className="font-black text-green-600">
        {t('replies', { count })}
      </span>
      {activity ? (
        <span className="text-[13px] font-bold text-blue">
          {chat(activityKey[activity.status], {
            name: people.botName(activity.botId),
          })}
        </span>
      ) : lastReply ? (
        <span className="text-[13px] text-muted">
          {t('lastReply', { time: lastReply })}
        </span>
      ) : null}
      {follower ? (
        <span className="inline-flex items-center gap-1 text-[13px] font-bold text-dark">
          <Eye className="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
          {t('follows', { name: people.botName(follower) })}
        </span>
      ) : null}
    </button>
  );
}

/**
 * Shows above the main composer that a bot is answering in a thread, because
 * thread turns stay out of the main transcript and its activity indicators.
 */
export function ThreadActivityNotice({
  messages,
  people,
  openRootId,
  onOpen,
}: {
  messages: Message[];
  people: ThreadPeople;
  openRootId?: string;
  onOpen: (message: Message, trigger: HTMLButtonElement) => void;
}) {
  const t = useTranslations('chat.thread');
  const active = messages.filter(
    (message) => message.threadActivity && message.id !== openRootId,
  );
  if (active.length === 0) return null;
  return (
    <div
      role="status"
      className="flex max-h-40 flex-col gap-1.5 overflow-y-auto"
    >
      {active.map((message) => {
        const activity = message.threadActivity!;
        return (
          <div
            key={message.id}
            className="flex min-h-11 flex-wrap items-center gap-x-2.5 gap-y-1 rounded-sm bg-blue-tint pl-2.5 text-[14px] font-bold text-blue"
          >
            <BotAvatar
              seed={people.botAvatarSeed(activity.botId)}
              mood={activity.status === 'running' ? 'thinking' : 'idle'}
              size={24}
              decorative
            />
            <span className="min-w-0 flex-1">
              {t('activity', {
                status: activity.status,
                name: people.botName(activity.botId),
              })}
            </span>
            <button
              type="button"
              onClick={(event) => onOpen(message, event.currentTarget)}
              className="min-h-11 rounded-sm border border-blue-line bg-paper px-3 text-[13px] font-bold text-blue transition-colors duration-150 hover:bg-blue-tint focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
            >
              {t('open')}
            </button>
          </div>
        );
      })}
    </div>
  );
}
