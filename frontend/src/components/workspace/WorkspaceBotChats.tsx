// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import {
  type FormEvent,
  type ReactNode,
  useCallback,
  useId,
  useRef,
  useState,
} from 'react';
import { Gauge, ListFilter, Plus } from 'lucide-react';
import { useFormatter, useTranslations } from 'next-intl';
import {
  Alert,
  Button,
  Eyebrow,
  Input,
  ModalDialog,
  Textarea,
} from '@/components/ui';
import { ContextUsageDrawer } from '@/components/chat/ContextUsageDrawer';
import { ContextUsagePanel } from '@/components/chat/ContextUsagePanel';
import { resolveErrorKey, type ErrorTranslationKey } from '@/lib/errors';
import type { useBotChats } from './useBotChats';

type ChatCollection = ReturnType<typeof useBotChats>;
type ChatForm =
  | { mode: 'create' }
  | { mode: 'rename' | 'context'; id: string; value: string };

const focusClass =
  'focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green';

/** Displays the active private chat and its context in the bot workspace. */
export function WorkspaceBotChats({
  workspaceId,
  botId,
  collection,
  botName,
  canChat,
  sidebar,
  children,
}: {
  workspaceId: string;
  botId: string;
  collection: ChatCollection;
  botName: string;
  canChat: boolean;
  sidebar: boolean;
  children: ReactNode;
}) {
  const t = useTranslations('workspace.chats');
  const format = useFormatter();
  const selectId = useId();
  const contextId = useId();
  const [contextOpen, setContextOpen] = useState(false);
  const [usageOpen, setUsageOpen] = useState(false);
  const closeUsage = useCallback(() => setUsageOpen(false), []);
  const tUsage = useTranslations('chat.contextUsage');
  const [form, setForm] = useState<ChatForm | null>(null);
  const { active, items, select, error, retry, loading, save } = collection;
  const nameOf = (chat: ChatCollection['items'][number]) =>
    chat.name || t(chat.isDefault ? 'defaultChat' : 'untitledChat');
  const action = canChat ? (
    <Button
      type="button"
      onClick={() => setForm({ mode: 'create' })}
      className="shrink-0"
    >
      <Plus size={16} aria-hidden="true" />
      {t('newChat')}
    </Button>
  ) : null;
  const status = error ? (
    <Alert tone="warning">
      {t('loadError')}{' '}
      <button
        type="button"
        className={`min-h-11 font-bold underline ${focusClass}`}
        onClick={retry}
      >
        {t('retry')}
      </button>
    </Alert>
  ) : loading ? (
    <p role="status" className="text-sm text-muted">
      {t('loading')}
    </p>
  ) : items.length === 0 ? (
    <p className="text-sm text-muted">{t('noChats')}</p>
  ) : null;

  return (
    <div
      className={
        sidebar
          ? 'flex min-h-0 min-w-0 flex-1 gap-4'
          : 'flex min-h-0 min-w-0 flex-1 flex-col gap-3'
      }
    >
      {sidebar ? (
        <nav
          aria-label={t('title')}
          className="flex w-[min(31%,240px)] shrink-0 flex-col gap-3 overflow-y-auto rounded-md border border-line bg-paper-2 p-3"
        >
          <Eyebrow>{t('title')}</Eyebrow>
          {action}
          {status}
          <ul className="space-y-1">
            {items.map((chat) => (
              <li key={chat.id}>
                <button
                  type="button"
                  aria-current={active?.id === chat.id ? 'true' : undefined}
                  onClick={() => select(chat.id)}
                  className={`block min-h-11 w-full rounded-sm border px-3 py-2 text-left text-sm ${focusClass} ${
                    active?.id === chat.id
                      ? 'border-mint-line bg-mint-soft font-black text-green-600'
                      : 'border-transparent font-bold text-ink hover:bg-paper'
                  }`}
                >
                  <span className="block break-words">{nameOf(chat)}</span>
                  {chat.createdAt ? (
                    <time
                      className="mt-0.5 block text-xs font-normal text-muted"
                      dateTime={chat.createdAt}
                    >
                      {format.dateTime(new Date(chat.createdAt), {
                        dateStyle: 'medium',
                        timeStyle: 'short',
                      })}
                    </time>
                  ) : null}
                </button>
              </li>
            ))}
          </ul>
        </nav>
      ) : (
        <div className="space-y-2">
          <div className="flex items-center gap-2">
            {items.length > 0 && active ? (
              <>
                <label htmlFor={selectId} className="sr-only">
                  {t('title')}
                </label>
                <select
                  id={selectId}
                  value={active.id}
                  onChange={(event) => select(event.target.value)}
                  className={`min-h-11 min-w-0 flex-1 rounded-sm border border-line-strong bg-paper px-3 text-sm font-bold text-ink ${focusClass}`}
                >
                  {items.map((chat) => (
                    <option key={chat.id} value={chat.id}>
                      {nameOf(chat)}
                    </option>
                  ))}
                </select>
              </>
            ) : null}
            {action}
          </div>
          {status}
        </div>
      )}

      <div className="flex min-h-0 min-w-0 flex-1 flex-col gap-3">
        {active ? (
          <section
            aria-label={t('currentChat')}
            className="flex flex-col gap-2"
          >
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-line pb-2">
              <h2 className="min-w-0 break-words text-lg font-black text-ink">
                {nameOf(active)}
              </h2>
              <div className="flex items-center gap-1">
                {canChat ? (
                  <Button
                    type="button"
                    variant="secondary"
                    onClick={() =>
                      setForm({
                        mode: 'rename',
                        id: active.id,
                        value: active.name,
                      })
                    }
                  >
                    {t('rename')}
                  </Button>
                ) : null}
                <Button
                  type="button"
                  variant="secondary"
                  aria-expanded={contextOpen}
                  aria-controls={contextOpen ? contextId : undefined}
                  onClick={() => setContextOpen((open) => !open)}
                >
                  <ListFilter size={16} aria-hidden="true" />
                  {t('context')}
                </Button>
                <Button
                  type="button"
                  variant="secondary"
                  aria-label={tUsage('open')}
                  title={tUsage('open')}
                  aria-expanded={usageOpen}
                  onClick={() => setUsageOpen(true)}
                >
                  <Gauge size={16} aria-hidden="true" />
                </Button>
              </div>
            </div>
            {contextOpen ? (
              <div
                id={contextId}
                className="flex items-start gap-2 rounded-md border border-line bg-paper-2 px-3 py-2.5"
              >
                <div className="min-w-0 flex-1">
                  <h3 className="text-sm font-bold text-ink">
                    {t('instructionsHeading')}
                  </h3>
                  <p className="max-h-28 overflow-auto whitespace-pre-wrap break-words text-sm text-ink">
                    {active.instructions || t('noInstructions')}
                  </p>
                  <p className="mt-1 text-xs text-muted">
                    {t('instructionsHint')}
                  </p>
                </div>
                {canChat ? (
                  <Button
                    type="button"
                    variant="secondary"
                    onClick={() =>
                      setForm({
                        mode: 'context',
                        id: active.id,
                        value: active.instructions,
                      })
                    }
                  >
                    {t('edit')}
                  </Button>
                ) : null}
              </div>
            ) : null}
          </section>
        ) : null}
        {children}
      </div>
      {usageOpen && active ? (
        <ContextUsageDrawer onClose={closeUsage}>
          <ContextUsagePanel
            workspaceId={workspaceId}
            conversationId={active.id}
            bots={[{ id: botId, name: botName }]}
          />
        </ContextUsageDrawer>
      ) : null}
      {form ? (
        <ChatSettingsDialog
          form={form}
          botName={botName}
          onClose={() => setForm(null)}
          save={save}
        />
      ) : null}
    </div>
  );
}

function ChatSettingsDialog({
  form,
  botName,
  onClose,
  save,
}: {
  form: ChatForm;
  botName: string;
  onClose: () => void;
  save: ChatCollection['save'];
}) {
  const t = useTranslations('workspace.chats');
  const actions = useTranslations('actions');
  const errors = useTranslations('errors');
  const [name, setName] = useState(form.mode === 'rename' ? form.value : '');
  const [instructions, setInstructions] = useState(
    form.mode === 'context' ? form.value : '',
  );
  const [saving, setSaving] = useState(false);
  const busy = useRef(false);
  const [error, setError] = useState<ErrorTranslationKey>();

  function close() {
    if (!busy.current) onClose();
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (busy.current) return;
    busy.current = true;
    setSaving(true);
    setError(undefined);
    try {
      if (form.mode === 'create') {
        await save({ name, instructions });
      } else {
        await save(
          form.mode === 'rename' ? { name } : { instructions },
          form.id,
        );
      }
      onClose();
    } catch (error) {
      setError(resolveErrorKey(error));
    } finally {
      busy.current = false;
      setSaving(false);
    }
  }

  return (
    <ModalDialog
      open
      onClose={close}
      title={
        form.mode === 'create'
          ? t('createTitle', { name: botName })
          : t(form.mode === 'rename' ? 'rename' : 'editContext')
      }
      subtitle={form.mode === 'create' ? t('createSubtitle') : undefined}
      closeLabel={actions('close')}
    >
      <form
        className="flex flex-col gap-4"
        onSubmit={(event) => void submit(event)}
      >
        {error ? <Alert tone="warning">{errors(error)}</Alert> : null}
        {form.mode !== 'context' ? (
          <Input
            label={t('nameField')}
            value={name}
            onChange={(event) => setName(event.target.value)}
            maxLength={100}
            disabled={saving}
          />
        ) : null}
        {form.mode !== 'rename' ? (
          <Textarea
            label={t('instructionsField')}
            value={instructions}
            onChange={(event) => setInstructions(event.target.value)}
            maxLength={4000}
            helperText={t('instructionsHint')}
            disabled={saving}
          />
        ) : null}
        {form.mode === 'create' ? (
          <p className="text-sm text-muted">{t('shared', { name: botName })}</p>
        ) : null}
        <div className="flex justify-end gap-2">
          <Button
            type="button"
            variant="secondary"
            onClick={close}
            disabled={saving}
          >
            {actions('cancel')}
          </Button>
          <Button type="submit" disabled={saving}>
            {saving
              ? actions('saving')
              : form.mode === 'create'
                ? t('create')
                : actions('save')}
          </Button>
        </div>
      </form>
    </ModalDialog>
  );
}
