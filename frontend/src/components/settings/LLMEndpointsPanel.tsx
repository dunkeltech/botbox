// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { type FormEvent, useEffect, useId, useState } from 'react';
import { useTranslations } from 'next-intl';

import { Alert, Button, Card, Input } from '@/components/ui';
import {
  ApiClientError,
  createLLMEndpoint,
  deleteLLMEndpoint,
  listLLMEndpointModels,
  listLLMEndpoints,
  updateLLMEndpoint,
} from '@/lib/api-client';
import type { LLMEndpoint, WorkspaceRole } from '@/types/api';

type ErrorMessageKey =
  'error' | 'errorConflict' | 'errorInUse' | 'errorValidation' | 'testFailed';

function errorMessageKey(err: unknown): ErrorMessageKey {
  if (!(err instanceof ApiClientError)) return 'error';
  switch (err.code) {
    case 'llm_endpoint.conflict':
      return 'errorConflict';
    case 'llm_endpoint.in_use':
      return 'errorInUse';
    case 'llm_endpoint.unreachable':
      return 'testFailed';
    case 'validation_error':
      return 'errorValidation';
    default:
      return 'error';
  }
}

export interface LLMEndpointsPanelProps {
  workspaceId: string;
  role: WorkspaceRole;
  /** Render nothing when older harnesses leave the endpoint routes unmocked (404). */
  ignoreMissing?: boolean;
}

/**
 * Workspace registry for OpenAI-compatible model servers such as LM Studio or
 * Ollama. Owners and admins manage endpoints and their write-only API keys;
 * everyone else sees which endpoints exist for their bots.
 */
export function LLMEndpointsPanel({
  workspaceId,
  role,
  ignoreMissing = false,
}: LLMEndpointsPanelProps) {
  const t = useTranslations('llmEndpoints');
  const canManage = role === 'owner' || role === 'admin';
  const formId = useId();

  const [endpoints, setEndpoints] = useState<LLMEndpoint[]>([]);
  const [loading, setLoading] = useState(true);
  const [hidden, setHidden] = useState(false);
  const [errorKey, setErrorKey] = useState<ErrorMessageKey | null>(null);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [testResults, setTestResults] = useState<Record<string, string[]>>({});

  const [name, setName] = useState('');
  const [baseUrl, setBaseUrl] = useState('');
  const [apiKey, setApiKey] = useState('');

  const [editingId, setEditingId] = useState<string | null>(null);
  const [editName, setEditName] = useState('');
  const [editBaseUrl, setEditBaseUrl] = useState('');
  const [editApiKey, setEditApiKey] = useState('');
  const [clearKey, setClearKey] = useState(false);

  useEffect(() => {
    let active = true;
    listLLMEndpoints(workspaceId)
      .then((result) => {
        if (active) setEndpoints(result.endpoints);
      })
      .catch((err: unknown) => {
        if (!active) return;
        if (
          ignoreMissing &&
          err instanceof ApiClientError &&
          err.status === 404
        ) {
          setHidden(true);
          return;
        }
        setErrorKey('error');
      })
      .finally(() => {
        if (active) setLoading(false);
      });
    return () => {
      active = false;
    };
  }, [workspaceId, ignoreMissing]);

  if (hidden) return null;

  function replace(endpoint: LLMEndpoint) {
    setEndpoints((previous) =>
      previous.map((item) => (item.id === endpoint.id ? endpoint : item)),
    );
  }

  async function add(event: FormEvent) {
    event.preventDefault();
    if (!canManage || busyId) return;
    setBusyId('new');
    setErrorKey(null);
    try {
      const created = await createLLMEndpoint(workspaceId, {
        name: name.trim(),
        baseUrl: baseUrl.trim(),
        ...(apiKey ? { apiKey } : {}),
      });
      setEndpoints((previous) => [...previous, created]);
      setName('');
      setBaseUrl('');
      setApiKey('');
    } catch (err) {
      setErrorKey(errorMessageKey(err));
    } finally {
      setBusyId(null);
    }
  }

  function startEdit(endpoint: LLMEndpoint) {
    setEditingId(endpoint.id);
    setEditName(endpoint.name);
    setEditBaseUrl(endpoint.baseUrl);
    setEditApiKey('');
    setClearKey(false);
    setErrorKey(null);
  }

  async function saveEdit(event: FormEvent, endpoint: LLMEndpoint) {
    event.preventDefault();
    if (!canManage || busyId) return;
    setBusyId(endpoint.id);
    setErrorKey(null);
    try {
      const updated = await updateLLMEndpoint(workspaceId, endpoint.id, {
        name: editName.trim(),
        baseUrl: editBaseUrl.trim(),
        ...(clearKey ? { clearApiKey: true } : {}),
        ...(!clearKey && editApiKey ? { apiKey: editApiKey } : {}),
      });
      replace(updated);
      setEditingId(null);
      setEditApiKey('');
    } catch (err) {
      setErrorKey(errorMessageKey(err));
    } finally {
      setBusyId(null);
    }
  }

  async function remove(endpoint: LLMEndpoint) {
    if (!canManage || busyId) return;
    setBusyId(endpoint.id);
    setErrorKey(null);
    try {
      await deleteLLMEndpoint(workspaceId, endpoint.id);
      setEndpoints((previous) =>
        previous.filter((item) => item.id !== endpoint.id),
      );
    } catch (err) {
      setErrorKey(errorMessageKey(err));
    } finally {
      setBusyId(null);
    }
  }

  async function test(endpoint: LLMEndpoint) {
    if (!canManage || busyId) return;
    setBusyId(endpoint.id);
    setErrorKey(null);
    try {
      const result = await listLLMEndpointModels(workspaceId, endpoint.id);
      setTestResults((previous) => ({
        ...previous,
        [endpoint.id]: result.models,
      }));
    } catch (err) {
      setTestResults((previous) => {
        const next = { ...previous };
        delete next[endpoint.id];
        return next;
      });
      setErrorKey(errorMessageKey(err));
    } finally {
      setBusyId(null);
    }
  }

  return (
    <Card className="p-5" id="llm-endpoints">
      <h2 className="text-[20px] font-black text-ink">{t('title')}</h2>
      <p className="mt-2 text-[14px] text-muted">{t('description')}</p>
      {errorKey && <Alert className="mt-3">{t(errorKey)}</Alert>}
      {loading ? (
        <p role="status" className="mt-3 text-muted">
          {t('loading')}
        </p>
      ) : (
        <ul className="my-4 space-y-3">
          {endpoints.map((endpoint) => {
            const busy = busyId !== null;
            const models = testResults[endpoint.id];
            return (
              <li
                key={endpoint.id}
                className="flex flex-col gap-3 border-b border-line pb-3"
              >
                <div className="flex flex-wrap items-center justify-between gap-3">
                  <div className="min-w-0">
                    <p className="font-bold text-ink">{endpoint.name}</p>
                    <p className="break-all font-mono text-[13px] text-ink-2">
                      {endpoint.baseUrl}
                    </p>
                    <p className="text-[13px] text-muted">
                      {endpoint.hasApiKey ? t('keyStored') : t('noKey')}
                      {' · '}
                      {t('botCount', { count: endpoint.botCount })}
                    </p>
                  </div>
                  {canManage && editingId !== endpoint.id && (
                    <div className="flex flex-wrap gap-2">
                      <Button
                        variant="secondary"
                        disabled={busy}
                        onClick={() => void test(endpoint)}
                        aria-label={t('testNamed', { name: endpoint.name })}
                      >
                        {busyId === endpoint.id ? t('testing') : t('test')}
                      </Button>
                      <Button
                        variant="secondary"
                        disabled={busy}
                        onClick={() => startEdit(endpoint)}
                        aria-label={t('editNamed', { name: endpoint.name })}
                      >
                        {t('edit')}
                      </Button>
                      <Button
                        variant="secondary"
                        disabled={busy || endpoint.botCount > 0}
                        onClick={() => void remove(endpoint)}
                        aria-label={t('removeNamed', { name: endpoint.name })}
                      >
                        {t('remove')}
                      </Button>
                    </div>
                  )}
                </div>
                {canManage && endpoint.botCount > 0 && (
                  <p className="text-[13px] text-muted">{t('inUseHint')}</p>
                )}
                {models && (
                  <div role="status" className="text-[14px] text-ink">
                    <p className="font-bold">
                      {t('testSucceeded', { count: models.length })}
                    </p>
                    {models.length > 0 && (
                      <ul className="mt-1 flex flex-wrap gap-2">
                        {models.map((model) => (
                          <li
                            key={model}
                            className="rounded-xs border border-line bg-paper-2 px-2 py-1 font-mono text-[13px]"
                          >
                            {model}
                          </li>
                        ))}
                      </ul>
                    )}
                  </div>
                )}
                {canManage && editingId === endpoint.id && (
                  <form
                    onSubmit={(event) => void saveEdit(event, endpoint)}
                    className="grid gap-3"
                    aria-label={t('editNamed', { name: endpoint.name })}
                  >
                    <Input
                      label={t('name')}
                      value={editName}
                      onChange={(event) => setEditName(event.target.value)}
                      required
                      maxLength={100}
                      disabled={busy}
                    />
                    <Input
                      label={t('baseUrl')}
                      value={editBaseUrl}
                      onChange={(event) => setEditBaseUrl(event.target.value)}
                      required
                      maxLength={512}
                      mono
                      disabled={busy}
                      helperText={t('baseUrlHint')}
                    />
                    <Input
                      label={t('replaceKey')}
                      type="password"
                      autoComplete="off"
                      value={editApiKey}
                      onChange={(event) => setEditApiKey(event.target.value)}
                      maxLength={4096}
                      disabled={busy || clearKey}
                      helperText={t('replaceKeyHint')}
                    />
                    {endpoint.hasApiKey && (
                      <label className="flex min-h-[44px] items-center gap-3 rounded-sm border border-line p-3">
                        <input
                          type="checkbox"
                          className="h-5 w-5 accent-green-600 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                          checked={clearKey}
                          disabled={busy}
                          onChange={(event) =>
                            setClearKey(event.target.checked)
                          }
                        />
                        <span className="font-bold text-ink">
                          {t('clearKey')}
                        </span>
                      </label>
                    )}
                    <div className="flex flex-wrap gap-2">
                      <Button type="submit" disabled={busy}>
                        {t('save')}
                      </Button>
                      <Button
                        type="button"
                        variant="secondary"
                        disabled={busy}
                        onClick={() => setEditingId(null)}
                      >
                        {t('cancel')}
                      </Button>
                    </div>
                  </form>
                )}
              </li>
            );
          })}
          {endpoints.length === 0 && (
            <li className="text-muted">{t('empty')}</li>
          )}
        </ul>
      )}
      {canManage && (
        <form
          id={formId}
          onSubmit={(event) => void add(event)}
          className="mt-4 grid gap-3"
          aria-label={t('addTitle')}
        >
          <Input
            label={t('name')}
            value={name}
            placeholder={t('namePlaceholder')}
            onChange={(event) => setName(event.target.value)}
            required
            maxLength={100}
            disabled={busyId !== null}
          />
          <Input
            label={t('baseUrl')}
            value={baseUrl}
            placeholder="http://localhost:1234/v1"
            onChange={(event) => setBaseUrl(event.target.value)}
            required
            maxLength={512}
            mono
            disabled={busyId !== null}
            helperText={t('baseUrlHint')}
          />
          <Input
            label={t('apiKey')}
            type="password"
            autoComplete="off"
            value={apiKey}
            onChange={(event) => setApiKey(event.target.value)}
            maxLength={4096}
            disabled={busyId !== null}
            helperText={t('apiKeyHint')}
          />
          <div>
            <Button type="submit" disabled={busyId !== null || loading}>
              {t('add')}
            </Button>
          </div>
        </form>
      )}
      <p className="mt-3 text-[14px] text-muted">{t('networkNotice')}</p>
    </Card>
  );
}
