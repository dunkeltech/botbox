// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useState } from 'react';
import { useTranslations } from 'next-intl';
import { Alert, Button, ModalDialog } from '@/components/ui';
import { requestJson } from '@/lib/api-client';
import { resolveErrorKey, type ErrorTranslationKey } from '@/lib/errors';

/** Confirms and resets the saved CLI session for one bot in this chat. */
export function ResetBotSessionButton({
  workspaceId,
  conversationId,
  botId,
  botName,
}: {
  workspaceId: string;
  conversationId: string;
  botId: string;
  botName: string;
}) {
  const t = useTranslations('chat');
  const actions = useTranslations('actions');
  const errors = useTranslations('errors');
  const [open, setOpen] = useState(false);
  const [pending, setPending] = useState(false);
  const [done, setDone] = useState(false);
  const [error, setError] = useState<ErrorTranslationKey | null>(null);

  async function reset() {
    if (pending) return;
    setPending(true);
    setError(null);
    try {
      await requestJson<void>(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/conversations/${encodeURIComponent(conversationId)}/bots/${encodeURIComponent(botId)}/session`,
        { method: 'DELETE' },
      );
      setOpen(false);
      setDone(true);
    } catch (err) {
      setError(resolveErrorKey(err));
    } finally {
      setPending(false);
    }
  }

  function close() {
    if (!pending) setOpen(false);
  }

  return (
    <div>
      <button
        type="button"
        className="min-h-11 rounded-sm px-2 text-left text-[13px] font-bold text-ink-2 hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
        onClick={() => {
          setDone(false);
          setError(null);
          setOpen(true);
        }}
      >
        {t('resetSessionForBot', { name: botName })}
      </button>
      {done ? (
        <p role="status" className="px-2 text-[13px] text-green-600">
          {t('resetSessionDone')}
        </p>
      ) : null}
      <ModalDialog
        open={open}
        title={t('resetSessionTitle', { name: botName })}
        closeLabel={actions('close')}
        onClose={close}
      >
        <p>{t('resetSessionWarning')}</p>
        {error ? <Alert tone="warning">{errors(error)}</Alert> : null}
        <div className="flex flex-wrap justify-end gap-3">
          <Button
            variant="secondary"
            disabled={pending}
            autoFocus
            onClick={close}
          >
            {actions('cancel')}
          </Button>
          <Button disabled={pending} onClick={() => void reset()}>
            {t(pending ? 'resettingSession' : 'resetSession')}
          </Button>
        </div>
      </ModalDialog>
    </div>
  );
}
