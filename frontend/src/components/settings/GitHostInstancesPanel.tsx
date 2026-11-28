// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { type FormEvent, useEffect, useState } from 'react';
import { useTranslations } from 'next-intl';
import { Alert, Button, Card, Input } from '@/components/ui';
import { requestJson } from '@/lib/api-client';
import type { WorkspaceRole } from '@/types/api';

type GitHostInstance = {
  name: string;
  origin: string;
};

type GitHostInstanceList = {
  instances: GitHostInstance[];
};

export type GitHostNamespace = 'gitlabInstances' | 'giteaInstances';

/** Manages the current workspace's approved self-hosted Git provider origins. */
export function GitHostInstancesPanel({
  workspaceId,
  role,
  namespace,
  endpointSegment,
}: {
  workspaceId: string;
  role: WorkspaceRole;
  namespace: GitHostNamespace;
  endpointSegment: 'gitlab-instances' | 'gitea-instances';
}) {
  const t = useTranslations(namespace);
  const [instances, setInstances] = useState<GitHostInstance[]>([]);
  const [name, setName] = useState('');
  const [origin, setOrigin] = useState('');
  const [busy, setBusy] = useState(false);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState(false);
  const canManage = role === 'owner' || role === 'admin';
  const path = `/api/workspaces/${workspaceId}/${endpointSegment}`;

  useEffect(() => {
    let active = true;
    requestJson<GitHostInstanceList>(path)
      .then((result) => {
        if (active) setInstances(result.instances);
      })
      .catch(() => {
        if (active) setError(true);
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [path]);

  async function add(event: FormEvent) {
    event.preventDefault();
    if (!canManage || busy) return;
    setBusy(true);
    setError(false);
    try {
      const instance = await requestJson<GitHostInstance>(path, {
        method: 'POST',
        body: { name, origin },
      });
      setInstances((previous) => [...previous, instance]);
      setName('');
      setOrigin('');
    } catch {
      setError(true);
    } finally {
      setBusy(false);
    }
  }

  async function remove(instance: GitHostInstance) {
    if (!canManage || busy) return;
    setBusy(true);
    setError(false);
    try {
      await requestJson<void>(path, {
        method: 'DELETE',
        body: { origin: instance.origin },
      });
      setInstances((previous) =>
        previous.filter((item) => item.origin !== instance.origin),
      );
    } catch {
      setError(true);
    } finally {
      setBusy(false);
    }
  }

  return (
    <Card className="p-5">
      <h2 className="text-[20px] font-black text-ink">{t('title')}</h2>
      <p className="mt-2 text-[14px] text-muted">{t('description')}</p>
      {error && <Alert className="mt-3">{t('error')}</Alert>}
      {loading ? (
        <p role="status" className="mt-3 text-muted">
          {t('loading')}
        </p>
      ) : (
        <ul className="my-4 space-y-3">
          {instances.map((instance) => (
            <li
              key={instance.origin}
              className="flex flex-wrap items-center justify-between gap-3 border-b border-line pb-3"
            >
              <div>
                <p className="font-bold text-ink">{instance.name}</p>
                <p className="break-all font-mono text-[13px] text-ink-2">
                  {instance.origin}
                </p>
              </div>
              {canManage && (
                <Button
                  variant="secondary"
                  disabled={busy}
                  onClick={() => void remove(instance)}
                  aria-label={t('removeNamed', { name: instance.name })}
                >
                  {t('remove')}
                </Button>
              )}
            </li>
          ))}
          {instances.length === 0 && (
            <li className="text-muted">{t('empty')}</li>
          )}
        </ul>
      )}
      {canManage && (
        <form onSubmit={(event) => void add(event)} className="mt-4 grid gap-3">
          <Input
            label={t('name')}
            value={name}
            onChange={(event) => setName(event.target.value)}
            required
            maxLength={100}
            disabled={busy}
          />
          <Input
            label={t('origin')}
            type="url"
            value={origin}
            onChange={(event) => setOrigin(event.target.value)}
            required
            maxLength={512}
            mono
            disabled={busy}
            helperText={t('originHint')}
          />
          <div>
            <Button
              type="submit"
              disabled={busy || loading || instances.length >= 20}
            >
              {t('add')}
            </Button>
          </div>
        </form>
      )}
      <p className="mt-3 text-[14px] text-muted">{t('revocation')}</p>
    </Card>
  );
}

/** Assigns workspace-approved self-hosted Git provider origins to one bot without changing network permissions. */
export function BotGitHostInstancesPanel({
  workspaceId,
  botId,
  canManage,
  namespace,
  endpointSegment,
}: {
  workspaceId: string;
  botId: string;
  canManage: boolean;
  namespace: GitHostNamespace;
  endpointSegment: 'gitlab-instances' | 'gitea-instances';
}) {
  const t = useTranslations(namespace);
  const [instances, setInstances] = useState<GitHostInstance[]>([]);
  const [selected, setSelected] = useState<string[]>([]);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(false);
  const [saved, setSaved] = useState(false);
  const path = `/api/workspaces/${workspaceId}/bots/${botId}/${endpointSegment}`;

  useEffect(() => {
    let active = true;
    void (async () => {
      try {
        const [available, assigned] = await Promise.all([
          requestJson<GitHostInstanceList>(
            `/api/workspaces/${workspaceId}/${endpointSegment}`,
          ),
          requestJson<GitHostInstanceList>(path),
        ]);
        if (active) {
          setInstances(available.instances);
          setSelected(assigned.instances.map((item) => item.origin));
          setLoading(false);
        }
      } catch {
        if (active) setError(true);
      }
    })();
    return () => {
      active = false;
    };
  }, [workspaceId, endpointSegment, path]);

  async function save() {
    if (!canManage || loading || busy) return;
    setBusy(true);
    setError(false);
    setSaved(false);
    try {
      const result = await requestJson<GitHostInstanceList>(path, {
        method: 'PUT',
        body: { origins: selected },
      });
      setSelected(result.instances.map((item) => item.origin));
      setSaved(true);
    } catch {
      setError(true);
    } finally {
      setBusy(false);
    }
  }

  return (
    <Card className="p-5">
      <h2 className="text-[20px] font-black text-ink">{t('botTitle')}</h2>
      <p className="mt-2 text-[14px] text-muted">{t('botDescription')}</p>
      {error && (
        <Alert tone="warning" className="mt-3">
          {t('error')}
        </Alert>
      )}
      {loading && !error && (
        <p role="status" className="mt-3 text-muted">
          {t('loading')}
        </p>
      )}
      {!loading && (
        <div className="my-4 grid gap-2">
          {instances.map((instance) => (
            <label
              key={instance.origin}
              className="flex min-h-[44px] items-center gap-3 rounded-sm border border-line p-3"
            >
              <input
                type="checkbox"
                className="h-5 w-5 accent-green-600 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                checked={selected.includes(instance.origin)}
                disabled={!canManage || busy}
                onChange={(event) => {
                  setSaved(false);
                  setSelected((previous) =>
                    event.target.checked
                      ? [...previous, instance.origin]
                      : previous.filter((origin) => origin !== instance.origin),
                  );
                }}
              />
              <span>
                <span className="block font-bold text-ink">
                  {instance.name}
                </span>
                <span className="break-all font-mono text-[13px] text-ink-2">
                  {instance.origin}
                </span>
              </span>
            </label>
          ))}
          {instances.length === 0 && (
            <p className="text-muted">{t('botEmpty')}</p>
          )}
        </div>
      )}
      {canManage && (
        <Button disabled={loading || busy} onClick={() => void save()}>
          {t('saveAssignments')}
        </Button>
      )}
      {saved && (
        <p role="status" className="mt-3 font-bold text-green-600">
          {t('saved')}
        </p>
      )}
    </Card>
  );
}
