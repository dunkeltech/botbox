// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import {
  AlertTriangle,
  ArrowRight,
  Check,
  Copy,
  ShieldCheck,
} from 'lucide-react';
import { useTranslations } from 'next-intl';
import { type FormEvent, useCallback, useEffect, useState } from 'react';

import {
  Alert,
  BotAvatar,
  Button,
  Card,
  Eyebrow,
  Input,
  Select,
} from '@/components/ui';
import { requestJson } from '@/lib/api-client';
import { type ErrorTranslationKey, resolveErrorKey } from '@/lib/errors';
import type { Bot, BotListResponse, WorkspaceRole } from '@/types/api';
import type { components } from '@/types/openapi.gen';

type SandboxHTTPGrant = components['schemas']['SandboxHTTPGrant'];
type SandboxHTTPGrantList = components['schemas']['SandboxHTTPGrantList'];

const RESERVED_PLATFORM_PORTS = new Set([5900, 6080, 9090, 9091, 9222]);

export interface SandboxAccessPanelProps {
  workspaceId: string;
  role: WorkspaceRole;
}

function parsePortValue(raw: string): number | null {
  const trimmed = raw.trim();
  if (!/^\d+$/.test(trimmed)) {
    return null;
  }
  const num = Number(trimmed);
  if (!Number.isInteger(num) || num < 1 || num > 65535) {
    return null;
  }
  return num;
}

function statusChipStyle(status: string): {
  pill: string;
  dot: string;
  key: 'statusRunning' | 'statusStopped' | 'statusCreating' | 'statusError';
} {
  if (status === 'running') {
    return {
      pill: 'border-mint-line bg-mint-soft text-green-600',
      dot: 'bg-green',
      key: 'statusRunning',
    };
  }
  if (status === 'creating' || status === 'starting') {
    return {
      pill: 'border-blue-line bg-blue-tint text-blue',
      dot: 'bg-blue',
      key: 'statusCreating',
    };
  }
  if (status === 'error') {
    return {
      pill: 'border-dashed border-amber-line bg-amber-tint text-amber',
      dot: 'bg-amber',
      key: 'statusError',
    };
  }
  return {
    pill: 'border-line bg-paper-2 text-muted',
    dot: 'bg-on-dark-faint',
    key: 'statusStopped',
  };
}

/**
 * Workspace settings panel for creating, listing, and revoking explicit
 * one-way inter-sandbox HTTP grants (Owner and Admin only).
 */
export function SandboxAccessPanel({
  workspaceId,
  role,
}: SandboxAccessPanelProps) {
  const t = useTranslations('workspaceSettings.sandboxAccess');
  const tErr = useTranslations('errors');

  const canManage = role === 'owner' || role === 'admin';

  const [grants, setGrants] = useState<SandboxHTTPGrant[]>([]);
  const [bots, setBots] = useState<Bot[]>([]);
  const [isLoading, setIsLoading] = useState(canManage);
  const [loadFailed, setLoadFailed] = useState(false);

  const [sourceBotId, setSourceBotId] = useState('');
  const [destinationBotId, setDestinationBotId] = useState('');
  const [portInput, setPortInput] = useState('8080');
  const [formWarning, setFormWarning] = useState<string | null>(null);
  const [actionErrorKey, setActionErrorKey] =
    useState<ErrorTranslationKey | null>(null);
  const [banner, setBanner] = useState<'created' | 'revoked' | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [revokingId, setRevokingId] = useState<string | null>(null);
  const [copiedId, setCopiedId] = useState<string | null>(null);

  const loadData = useCallback(async () => {
    if (!canManage) {
      setIsLoading(false);
      return;
    }
    setIsLoading(true);
    setLoadFailed(false);
    try {
      const [grantResp, botResp] = await Promise.all([
        requestJson<SandboxHTTPGrantList>(
          `/api/workspaces/${encodeURIComponent(workspaceId)}/sandbox-grants`,
        ),
        requestJson<BotListResponse>(
          `/api/workspaces/${encodeURIComponent(workspaceId)}/bots`,
        ),
      ]);
      const nextBots = botResp.bots ?? [];
      setGrants(grantResp.grants ?? []);
      setBots(nextBots);
      setSourceBotId((prev) => prev || nextBots[0]?.id || '');
      setDestinationBotId(
        (prev) => prev || nextBots[1]?.id || nextBots[0]?.id || '',
      );
    } catch {
      setLoadFailed(true);
    } finally {
      setIsLoading(false);
    }
  }, [canManage, workspaceId]);

  useEffect(() => {
    void loadData();
  }, [loadData]);

  const handleCopy = async (grant: SandboxHTTPGrant) => {
    try {
      await navigator.clipboard.writeText(grant.internalUrl);
      setCopiedId(grant.id);
      window.setTimeout(() => {
        setCopiedId((prev) => (prev === grant.id ? null : prev));
      }, 2000);
    } catch {
      setCopiedId(null);
    }
  };

  const handleCreate = async (event: FormEvent) => {
    event.preventDefault();
    setFormWarning(null);
    setActionErrorKey(null);
    setBanner(null);

    if (!sourceBotId || !destinationBotId || sourceBotId === destinationBotId) {
      setFormWarning(t('invalidSameBot'));
      return;
    }
    const parsedPort = parsePortValue(portInput);
    if (parsedPort === null) {
      setFormWarning(t('invalidPort'));
      return;
    }
    if (RESERVED_PLATFORM_PORTS.has(parsedPort)) {
      setFormWarning(t('reservedPort', { port: parsedPort }));
      return;
    }

    setSubmitting(true);
    try {
      const created = await requestJson<SandboxHTTPGrant>(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/sandbox-grants`,
        {
          method: 'POST',
          body: JSON.stringify({
            sourceBotId,
            destinationBotId,
            destinationPort: parsedPort,
            protocol: 'http',
          }),
        },
      );
      setGrants((prev) => [created, ...prev]);
      setBanner('created');
    } catch (err) {
      setActionErrorKey(resolveErrorKey(err));
    } finally {
      setSubmitting(false);
    }
  };

  const handleRevoke = async (grantId: string) => {
    setActionErrorKey(null);
    setBanner(null);
    setRevokingId(grantId);
    try {
      await requestJson<void>(
        `/api/workspaces/${encodeURIComponent(workspaceId)}/sandbox-grants/${encodeURIComponent(grantId)}`,
        { method: 'DELETE' },
      );
      setGrants((prev) => prev.filter((item) => item.id !== grantId));
      setBanner('revoked');
    } catch (err) {
      setActionErrorKey(resolveErrorKey(err));
    } finally {
      setRevokingId(null);
    }
  };

  if (!canManage) {
    return (
      <Card className="p-6">
        <div className="flex items-start gap-3">
          <div className="grid h-10 w-10 shrink-0 place-items-center rounded-sm border border-line bg-paper-2 text-muted">
            <ShieldCheck className="h-5 w-5" aria-hidden="true" />
          </div>
          <div className="flex flex-col gap-1">
            <span className="inline-flex w-fit items-center rounded-pill border border-amber-line border-dashed bg-amber-tint px-2.5 py-0.5 text-[12px] font-bold text-amber">
              {t('adminOnlyBadge')}
            </span>
            <h2 className="text-[20px] font-black text-ink">
              {t('adminOnlyTitle')}
            </h2>
            <p className="text-[14px] leading-[1.6] text-ink-2">
              {t('adminOnlyBody')}
            </p>
          </div>
        </div>
      </Card>
    );
  }

  const parsedPort = parsePortValue(portInput);
  const previewBot = bots.find((b) => b.id === destinationBotId);
  const sourceBot = bots.find((b) => b.id === sourceBotId);
  const previewValid =
    Boolean(previewBot) &&
    parsedPort !== null &&
    !RESERVED_PLATFORM_PORTS.has(parsedPort);
  const previewUrl = previewValid
    ? `http://${previewBot!.id}.sandbox.botbox.internal:${parsedPort}`
    : null;

  return (
    <div className="flex flex-col gap-6">
      {banner === 'created' ? (
        <Alert tone="success">{t('createdBanner')}</Alert>
      ) : null}
      {banner === 'revoked' ? (
        <Alert tone="warning">{t('revokedBanner')}</Alert>
      ) : null}
      {actionErrorKey ? (
        <Alert tone="warning">{tErr(actionErrorKey)}</Alert>
      ) : null}

      <Card className="p-6">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="flex flex-col gap-1">
            <Eyebrow>{t('grantsEyebrow')}</Eyebrow>
            <h2 className="text-[22px] font-black leading-[1.3] text-ink">
              {t('grantsTitle')}
            </h2>
            <p className="text-[14px] leading-[1.5] text-ink-2">
              {t('grantsLead')}
            </p>
          </div>
          <span className="inline-flex items-center gap-1.5 rounded-pill border border-mint-line bg-mint-soft px-3 py-1 text-[12px] font-bold text-green-600">
            <span
              className="h-2 w-2 rounded-pill bg-green"
              aria-hidden="true"
            />
            {t('activeBadge', { count: grants.length })}
          </span>
        </div>

        <div className="mt-5">
          {isLoading ? (
            <p role="status" className="text-[14px] text-muted">
              {t('loading')}
            </p>
          ) : loadFailed ? (
            <Alert tone="warning">{t('loadError')}</Alert>
          ) : grants.length === 0 ? (
            <p className="rounded-md border border-line bg-paper-2 px-4 py-4 text-[14px] text-muted">
              {t('empty')}
            </p>
          ) : (
            <div className="overflow-x-auto rounded-md border border-line">
              <table className="w-full border-collapse text-left text-[14px]">
                <thead>
                  <tr className="border-b border-line bg-paper-2 text-[11px] font-bold uppercase tracking-[0.06em] text-muted">
                    <th className="px-3.5 py-2.5">{t('colRoute')}</th>
                    <th className="px-3.5 py-2.5">{t('colProtocolPort')}</th>
                    <th className="px-3.5 py-2.5">{t('colInternalUrl')}</th>
                    <th className="px-3.5 py-2.5">{t('colStatus')}</th>
                    <th className="px-3.5 py-2.5 text-right">
                      {t('colAction')}
                    </th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-line">
                  {grants.map((grant) => {
                    const chip = statusChipStyle(grant.destinationStatus);
                    const isCopied = copiedId === grant.id;
                    const isRevoking = revokingId === grant.id;
                    return (
                      <tr key={grant.id} className="align-middle">
                        <td className="px-3.5 py-3">
                          <div className="flex flex-wrap items-center gap-2">
                            <span className="inline-flex items-center gap-1.5 rounded-sm border border-line bg-paper-2 px-2 py-1 font-bold text-ink">
                              <BotAvatar
                                seed={grant.sourceBotAvatarSeed}
                                size={22}
                                decorative
                              />
                              <span>{grant.sourceBotName}</span>
                            </span>
                            <ArrowRight
                              className="h-4 w-4 shrink-0 text-muted"
                              aria-hidden="true"
                            />
                            <span className="inline-flex items-center gap-1.5 rounded-sm border border-line bg-paper-2 px-2 py-1 font-bold text-ink">
                              <BotAvatar
                                seed={grant.destinationBotAvatarSeed}
                                size={22}
                                decorative
                              />
                              <span>{grant.destinationBotName}</span>
                            </span>
                          </div>
                        </td>
                        <td className="px-3.5 py-3">
                          <div className="flex items-center gap-1.5">
                            <span className="rounded-xs border border-blue-line bg-blue-tint px-2 py-0.5 font-mono text-[12px] font-bold uppercase text-blue">
                              {grant.protocol}
                            </span>
                            <span className="font-mono text-[13px] font-bold text-ink">
                              :{grant.destinationPort}
                            </span>
                          </div>
                        </td>
                        <td className="px-3.5 py-3">
                          <div className="flex items-center gap-2">
                            <code className="max-w-[260px] truncate rounded-xs border border-line bg-paper-2 px-2 py-1 font-mono text-[12px] text-ink-2">
                              {grant.internalUrl}
                            </code>
                            <Button
                              variant="secondary"
                              type="button"
                              onClick={() => void handleCopy(grant)}
                              className="min-h-[44px] shrink-0 px-3 text-[13px]"
                            >
                              {isCopied ? (
                                <Check className="h-4 w-4" aria-hidden="true" />
                              ) : (
                                <Copy className="h-4 w-4" aria-hidden="true" />
                              )}
                              <span>
                                {isCopied ? t('copiedUrl') : t('copyUrl')}
                              </span>
                            </Button>
                          </div>
                        </td>
                        <td className="px-3.5 py-3">
                          <div className="flex flex-col gap-0.5">
                            <span
                              className={`inline-flex w-fit items-center gap-1.5 rounded-pill border px-2.5 py-0.5 text-[12px] font-bold ${chip.pill}`}
                            >
                              <span
                                className={`h-1.5 w-1.5 rounded-pill ${chip.dot}`}
                                aria-hidden="true"
                              />
                              {t(chip.key)}
                            </span>
                            <span className="text-[12px] text-muted">
                              {grant.destinationStatus === 'running'
                                ? grant.createdByName
                                  ? `${t('runningHint', { port: grant.destinationPort })} · ${t('addedBy', { name: grant.createdByName })}`
                                  : t('runningHint', {
                                      port: grant.destinationPort,
                                    })
                                : t('stoppedHint')}
                            </span>
                          </div>
                        </td>
                        <td className="px-3.5 py-3 text-right">
                          <button
                            type="button"
                            disabled={isRevoking}
                            onClick={() => void handleRevoke(grant.id)}
                            className="inline-flex min-h-[44px] items-center justify-center rounded-sm border-[1.5px] border-dashed border-amber-line bg-amber-tint px-3.5 text-[13px] font-bold text-amber transition duration-150 hover:bg-paper focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green disabled:cursor-not-allowed disabled:opacity-60"
                          >
                            {isRevoking ? t('revoking') : t('revoke')}
                          </button>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </div>

        <div className="mt-4 flex items-start gap-2.5 rounded-sm border border-amber-line bg-amber-tint px-3.5 py-3 text-[13px] leading-[1.5] text-amber">
          <AlertTriangle
            className="mt-0.5 h-4 w-4 shrink-0"
            aria-hidden="true"
          />
          <p>{t('revokeNotice')}</p>
        </div>
      </Card>

      <Card className="p-6">
        <div className="flex flex-col gap-1">
          <Eyebrow>{t('createEyebrow')}</Eyebrow>
          <h2 className="text-[22px] font-black leading-[1.3] text-ink">
            {t('createTitle')}
          </h2>
          <p className="text-[14px] leading-[1.5] text-ink-2">
            {t('createLead')}
          </p>
        </div>

        {bots.length < 2 ? (
          <p className="mt-4 rounded-md border border-line bg-paper-2 px-4 py-3 text-[14px] text-muted">
            {t('needTwoBots')}
          </p>
        ) : (
          <form
            onSubmit={(e) => void handleCreate(e)}
            className="mt-5 flex flex-col gap-5"
          >
            <div className="grid gap-4 md:grid-cols-2">
              <Select
                label={t('sourceLabel')}
                value={sourceBotId}
                onChange={(e) => setSourceBotId(e.target.value)}
              >
                {bots.map((bot) => (
                  <option key={bot.id} value={bot.id}>
                    {bot.name}
                  </option>
                ))}
              </Select>

              <Select
                label={t('destinationLabel')}
                value={destinationBotId}
                onChange={(e) => setDestinationBotId(e.target.value)}
              >
                {bots.map((bot) => (
                  <option key={bot.id} value={bot.id}>
                    {bot.name}
                  </option>
                ))}
              </Select>

              <Input
                label={t('portLabel')}
                type="number"
                min={1}
                max={65535}
                step={1}
                mono
                value={portInput}
                onChange={(e) => setPortInput(e.target.value)}
                helperText={t('portHelper')}
              />

              <div className="flex flex-col gap-1.5">
                <span className="text-[14px] font-bold text-ink">
                  {t('protocolLabel')}
                </span>
                <div
                  role="group"
                  aria-label={t('protocolLabel')}
                  className="inline-flex min-h-[44px] items-center gap-1 rounded-md border border-line bg-paper-2 p-1"
                >
                  <button
                    type="button"
                    aria-pressed="true"
                    className="inline-flex min-h-[36px] flex-1 items-center justify-center rounded-sm bg-dark px-3 text-[14px] font-bold text-paper focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                  >
                    {t('protocolHttp')}
                  </button>
                  <button
                    type="button"
                    disabled
                    aria-pressed="false"
                    className="inline-flex min-h-[36px] flex-1 cursor-not-allowed items-center justify-center rounded-sm px-3 text-[13px] font-bold text-muted opacity-70"
                  >
                    {t('protocolTcpPlanned')}
                  </button>
                </div>
              </div>
            </div>

            {formWarning ? <Alert tone="warning">{formWarning}</Alert> : null}

            <div className="rounded-md border border-line bg-paper-2 px-4 py-3.5">
              <p className="text-[11px] font-bold uppercase tracking-[0.06em] text-muted">
                {t('previewLabel')}
              </p>
              {previewUrl && previewBot ? (
                <>
                  <p className="mt-1 break-all font-mono text-[14px] font-bold text-green-600">
                    {previewUrl}
                  </p>
                  <p className="mt-1 text-[13px] text-muted">
                    {t('previewHint', {
                      port: parsedPort!,
                      botName: previewBot.name,
                    })}
                  </p>
                </>
              ) : (
                <p className="mt-1 text-[13px] text-muted">
                  {t('previewPlaceholder')}
                </p>
              )}
            </div>

            <div className="flex flex-wrap items-center justify-between gap-3">
              <p className="text-[13px] text-muted">{t('auditHint')}</p>
              <Button type="submit" arrow disabled={submitting}>
                {submitting ? t('submittingCreate') : t('submitCreate')}
              </Button>
            </div>
          </form>
        )}
      </Card>

      <div className="rounded-lg bg-terminal p-6 text-on-dark shadow-card">
        <Eyebrow>{t('loopbackEyebrow')}</Eyebrow>
        <h2 className="mt-1 text-[20px] font-black text-paper">
          {t('loopbackTitle')}
        </h2>

        <div className="mt-4 rounded-md bg-dark-2 p-4 font-mono text-[13px] leading-[1.6]">
          <p className="text-on-dark-muted">
            {t('loopbackCommentTarget', {
              botName: previewBot?.name ?? 'destination-bot',
            })}
          </p>
          <p className="text-on-dark">{t('loopbackCmdTarget')}</p>
          <p className="mt-2 text-on-dark-muted">
            {t('loopbackCommentSource', {
              botName: sourceBot?.name ?? 'source-bot',
            })}
          </p>
          <p className="break-all text-green-light">
            {t('loopbackCmdSource', {
              botId: previewBot?.id ?? 'destination-bot-id',
            })}
          </p>
        </div>

        <div className="mt-4 grid gap-3 md:grid-cols-3">
          <div className="rounded-md border border-dark bg-dark-2 p-3.5">
            <p className="font-mono text-[12px] font-bold text-green-light">
              {t('invariant1Title')}
            </p>
            <p className="mt-1 text-[13px] leading-[1.5] text-on-dark">
              {t('invariant1Body')}
            </p>
          </div>
          <div className="rounded-md border border-dark bg-dark-2 p-3.5">
            <p className="font-mono text-[12px] font-bold text-green-light">
              {t('invariant2Title')}
            </p>
            <p className="mt-1 text-[13px] leading-[1.5] text-on-dark">
              {t('invariant2Body')}
            </p>
          </div>
          <div className="rounded-md border border-dark bg-dark-2 p-3.5">
            <p className="font-mono text-[12px] font-bold text-green-light">
              {t('invariant3Title')}
            </p>
            <p className="mt-1 text-[13px] leading-[1.5] text-on-dark">
              {t('invariant3Body')}
            </p>
          </div>
        </div>
      </div>
    </div>
  );
}
