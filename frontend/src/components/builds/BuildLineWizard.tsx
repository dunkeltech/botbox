// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useQuery } from '@tanstack/react-query';
import { useTranslations } from 'next-intl';
import { useRouter } from 'next/navigation';
import { useMemo, useState } from 'react';

import {
  Alert,
  Button,
  Card,
  Eyebrow,
  Input,
  RadioCardGroup,
  Select,
} from '@/components/ui';
import {
  createBot,
  listBots,
  listMembers,
  listModelPrices,
  listWorkspaceSecrets,
  requestJson,
} from '@/lib/api-client';
import { resolveErrorKey } from '@/lib/errors';
import type { WorkspaceRole } from '@/types/api';

import {
  type BuildLine,
  type BuildLineStep,
  type DraftRole,
  type GitProvider,
  type TemplateKey,
  chatName,
  randomName,
  seedFor,
  startRun,
  templateWorkflow,
  useBuildsRefresh,
  workspaceURL,
} from './useBuilds';
import { Switch } from './Switch';
import { WizardSteps } from './WizardSteps';
import { WizardTeam } from './WizardTeam';

export interface DraftBot {
  /** Set for a bot that exists, or once a new bot was created. */
  id?: string;
  name: string;
  seed: string;
}

export interface TeamRole extends DraftRole {
  bots: DraftBot[];
}

export interface Draft {
  name: string;
  provider: GitProvider;
  origin: string;
  projectPath: string;
  tokenSecretId: string;
  budget: string;
  hours: string;
  parallel: string;
  /** The line picks up issues that carry autoLabel. */
  auto: boolean;
  autoLabel: string;
  template: TemplateKey;
  roles: TeamRole[];
  leadKey: string;
  steps: BuildLineStep[];
  people: string[];
  model: string;
  issue: string;
}

const DEFAULT_LABEL = 'bot-ready';

const ORIGINS: Record<'gitlab' | 'github', string> = {
  gitlab: 'https://gitlab.com:443',
  github: 'https://github.com:443',
};

type Tab = 'basics' | 'team' | 'steps' | 'start';

/** API host that a token secret must be scoped to. */
export function apiHost(provider: GitProvider, origin: string): string {
  if (provider === 'github') return 'api.github.com';
  try {
    return new URL(origin).hostname;
  } catch {
    return '';
  }
}

function fromLine(line: BuildLine): Draft {
  const lead = line.roles.find((role) =>
    role.bots.some((bot) => bot.id === line.leadBotId),
  );
  return {
    name: line.name,
    provider: line.gitProvider,
    origin: line.gitOrigin,
    projectPath: line.projectPath,
    tokenSecretId: line.gitTokenSecretId ?? '',
    budget: line.runBudgetMicros
      ? String(line.runBudgetMicros / 1_000_000)
      : '',
    hours: String(line.runTimeLimitMinutes / 60),
    parallel: String(line.maxParallelRuns),
    auto: !!line.autoLabel,
    autoLabel: line.autoLabel ?? DEFAULT_LABEL,
    template: 'blank',
    roles: line.roles.map((role) => ({
      key: role.key,
      name: role.name,
      roleTemplateId: '',
      bots: role.bots.map((bot) => ({
        id: bot.id,
        name: bot.name,
        seed: bot.avatarSeed,
      })),
    })),
    leadKey: lead?.key ?? line.roles[0]?.key ?? '',
    steps: line.steps,
    people: [],
    model: '',
    issue: '',
  };
}

/**
 * Sets up a build line in four steps, or edits one in three (ADR-0070). New
 * bots are created with the bot API first; the line then names them by ID.
 */
export function BuildLineWizard({
  workspaceId,
  role,
  userId,
  line,
}: {
  workspaceId: string;
  role: WorkspaceRole;
  userId: string;
  line?: BuildLine;
}) {
  const t = useTranslations('builds');
  const errors = useTranslations('errors');
  const router = useRouter();
  const refresh = useBuildsRefresh(workspaceId);
  const editing = !!line;
  const admin = role === 'owner' || role === 'admin';
  const [tab, setTab] = useState<Tab>('basics');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [draft, setDraft] = useState<Draft>(() => {
    if (line) return fromLine(line);
    const workflow = templateWorkflow('feature', (id) => t(`template.${id}`));
    const used: string[] = [];
    const roles = workflow.roles.map((r) => {
      const count = r.key === 'developer' ? 2 : 1;
      const bots = Array.from({ length: count }, () => {
        const name = randomName(used);
        used.push(name);
        return { name, seed: seedFor(name) };
      });
      return { ...r, bots };
    });
    return {
      name: t('defaultName'),
      provider: 'gitlab',
      origin: ORIGINS.gitlab,
      projectPath: '',
      tokenSecretId: '',
      budget: '25',
      hours: '8',
      parallel: '2',
      auto: false,
      autoLabel: DEFAULT_LABEL,
      template: 'feature',
      roles,
      leadKey: 'lead',
      steps: workflow.steps,
      people: [],
      model: '',
      issue: '',
    };
  });
  const update = (patch: Partial<Draft>) =>
    setDraft((d) => ({ ...d, ...patch }));

  const bots = useQuery({
    queryKey: ['bots', workspaceId],
    queryFn: () => listBots(workspaceId),
  });
  const members = useQuery({
    queryKey: ['members', workspaceId],
    queryFn: () => listMembers(workspaceId),
  });
  const prices = useQuery({
    queryKey: ['model-prices', workspaceId],
    queryFn: () => listModelPrices(workspaceId),
  });
  const secrets = useQuery({
    queryKey: ['workspace-secrets', workspaceId],
    queryFn: () => listWorkspaceSecrets(workspaceId),
    enabled: admin,
  });
  const gitlab = useQuery({
    queryKey: ['gitlab-instances', workspaceId],
    queryFn: () =>
      requestJson<{ instances: { name: string; origin: string }[] }>(
        workspaceURL(workspaceId, '/gitlab-instances'),
      ),
  });
  const gitea = useQuery({
    queryKey: ['gitea-instances', workspaceId],
    queryFn: () =>
      requestJson<{ instances: { name: string; origin: string }[] }>(
        workspaceURL(workspaceId, '/gitea-instances'),
      ),
  });
  const roleTemplates = useQuery({
    queryKey: ['role-templates', workspaceId],
    queryFn: () =>
      requestJson<{ templates: { id: string; name: string }[] }>(
        workspaceURL(workspaceId, '/role-templates'),
      ),
  });

  const origins = useMemo(() => {
    if (draft.provider === 'github')
      return [{ name: 'GitHub', origin: ORIGINS.github }];
    if (draft.provider === 'gitea') return gitea.data?.instances ?? [];
    return [
      { name: 'GitLab.com', origin: ORIGINS.gitlab },
      ...(gitlab.data?.instances ?? []),
    ];
  }, [draft.provider, gitlab.data, gitea.data]);
  const host = apiHost(draft.provider, draft.origin);
  const tokens = (secrets.data?.secrets ?? []).filter(
    (s) => s.domainMatch.toLowerCase() === host.toLowerCase(),
  );

  const newBots = draft.roles.flatMap((r) => r.bots).filter((b) => !b.id);
  const totalBots = draft.roles.reduce((n, r) => n + r.bots.length, 0);
  const problems: string[] = [];
  if (!draft.name.trim()) problems.push(t('problems.name'));
  if (
    !/^[A-Za-z0-9_][A-Za-z0-9_.-]*(\/[A-Za-z0-9_][A-Za-z0-9_.-]*)+$/.test(
      draft.projectPath,
    )
  )
    problems.push(t('problems.project'));
  if (!draft.origin) problems.push(t('problems.origin'));
  for (const r of draft.roles)
    if (r.bots.length === 0)
      problems.push(t('problems.roleWithoutBot', { role: r.name }));
  if (newBots.length > 0 && !draft.model) problems.push(t('problems.model'));
  if (draft.steps.length === 0) problems.push(t('problems.steps'));
  // A comma would name two labels; Git hosts then want both on one issue.
  if (draft.auto && (!draft.autoLabel.trim() || draft.autoLabel.includes(',')))
    problems.push(t('problems.label'));
  const tokenMissing = !draft.tokenSecretId;

  const tabs: Tab[] = editing
    ? ['basics', 'team', 'steps']
    : ['basics', 'team', 'steps', 'start'];
  const index = tabs.indexOf(tab);

  const pickup = (
    <Card className="flex flex-col gap-4 p-6">
      <div className="flex items-center justify-between gap-5">
        <span>
          <h2 className="text-[18px] font-black">{t('pickup.title')}</h2>
          <p className="text-[14px] text-muted">
            {draft.auto ? t('pickup.on') : t('pickup.off')}
          </p>
        </span>
        <Switch
          label={t('pickup.title')}
          checked={draft.auto}
          onChange={(auto) => update({ auto })}
        />
      </div>
      {draft.auto ? (
        <Input
          label={t('pickup.label')}
          value={draft.autoLabel}
          maxLength={100}
          helperText={t('pickup.labelHelp')}
          onChange={(e) => update({ autoLabel: e.target.value })}
        />
      ) : null}
    </Card>
  );

  async function save() {
    if (problems.length > 0) {
      setError(problems.join(' '));
      return;
    }
    setBusy(true);
    setError(null);
    try {
      const [provider, ...model] = draft.model.split('|');
      // New bots are created one by one. A failed save keeps the ones that
      // exist, so a retry does not create them twice.
      const roles: TeamRole[] = [];
      for (const r of draft.roles) {
        const created: DraftBot[] = [];
        for (const bot of r.bots) {
          if (bot.id) {
            created.push(bot);
            continue;
          }
          const made = await createBot(workspaceId, {
            name: bot.name.trim(),
            avatarSeed: bot.seed,
            llmMode: 'cli',
            llmProvider: provider ?? '',
            llmModel: model.join('|'),
            ...(r.roleTemplateId ? { roleTemplateId: r.roleTemplateId } : {}),
          });
          created.push({ ...bot, id: made.id });
          setDraft((d) => ({
            ...d,
            roles: d.roles.map((x) =>
              x.key === r.key
                ? {
                    ...x,
                    bots: x.bots.map((b) =>
                      b.seed === bot.seed ? { ...b, id: made.id } : b,
                    ),
                  }
                : x,
            ),
          }));
        }
        roles.push({ ...r, bots: created });
      }
      const lead = roles.find((r) => r.key === draft.leadKey) ?? roles[0];
      const budget = Number(draft.budget);
      const body = {
        name: draft.name.trim(),
        gitProvider: draft.provider,
        gitOrigin: draft.origin,
        projectPath: draft.projectPath.trim(),
        ...(draft.tokenSecretId
          ? { gitTokenSecretId: draft.tokenSecretId }
          : {}),
        leadBotId: lead?.bots[0]?.id ?? '',
        ...(draft.budget.trim() && budget > 0
          ? { runBudgetMicros: Math.round(budget * 1_000_000) }
          : {}),
        runTimeLimitMinutes: Math.round(Number(draft.hours) * 60),
        maxParallelRuns: Number(draft.parallel),
        ...(draft.auto ? { autoLabel: draft.autoLabel.trim() } : {}),
        roles: roles.map((r) => ({
          key: r.key,
          name: r.name.trim(),
          botIds: r.bots.map((b) => b.id ?? ''),
        })),
        // A split that no longer fits, for example after the lead role
        // changed, is dropped instead of rejected.
        steps: draft.steps.map((s) => {
          const bots = roles.find((r) => r.key === s.role)?.bots.length ?? 0;
          const keep =
            !!s.split &&
            s.kind === 'bot' &&
            s.role !== draft.leadKey &&
            bots > 1;
          return { ...s, split: keep ? true : undefined };
        }),
      };
      if (line) {
        await requestJson<BuildLine>(
          workspaceURL(
            workspaceId,
            `/build-lines/${encodeURIComponent(line.id)}`,
          ),
          {
            method: 'PUT',
            body: { ...body, version: line.version },
          },
        );
        await refresh();
        router.push('/builds');
        return;
      }
      const saved = await requestJson<BuildLine>(
        workspaceURL(workspaceId, '/build-lines'),
        {
          method: 'POST',
          body: { ...body, memberUserIds: draft.people },
        },
      );
      const issue = Number(draft.issue);
      if (
        draft.issue.trim() &&
        Number.isInteger(issue) &&
        issue > 0 &&
        saved.ready
      ) {
        const run = await startRun(workspaceId, saved.id, issue);
        await refresh();
        router.push(`/builds/runs/${run.id}`);
        return;
      }
      await refresh();
      router.push('/builds');
    } catch (err) {
      setError(errors(resolveErrorKey(err)));
    } finally {
      setBusy(false);
    }
  }

  const tokenHelp = admin
    ? t('basics.tokenHelp', { host })
    : t('basics.tokenAdminOnly');

  return (
    <div className="mx-auto flex w-full max-w-[1360px] flex-col gap-6 px-4 py-8 sm:px-6">
      <div className="flex flex-col gap-1.5">
        <Eyebrow>{editing ? t('editEyebrow') : t('newEyebrow')}</Eyebrow>
        <h1 className="text-[32px] font-black leading-[1.15] tracking-[-0.01em] sm:text-[44px]">
          {t(`heading.${tab}`)}
        </h1>
        <p className="max-w-[680px] text-ink-2">{t(`lead.${tab}`)}</p>
      </div>
      <nav
        aria-label={t('wizardSteps')}
        className="flex flex-wrap gap-1 rounded-md border border-line bg-paper p-1"
      >
        {tabs.map((key, i) => (
          <button
            key={key}
            type="button"
            aria-current={key === tab ? 'step' : undefined}
            onClick={() => setTab(key)}
            className={`flex min-h-[48px] flex-[1_1_180px] items-center gap-2.5 rounded-sm px-3.5 text-left text-[15px] font-bold focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green ${key === tab ? 'bg-dark text-paper' : 'text-ink-2 hover:bg-mint-soft'}`}
          >
            <span
              aria-hidden="true"
              className={`grid h-6 w-6 place-items-center rounded-xs text-[13px] font-black ${key === tab ? 'bg-green-light text-terminal' : 'bg-mint-soft text-green-600'}`}
            >
              {i + 1}
            </span>
            {t(`tab.${key}`)}
          </button>
        ))}
      </nav>
      <div className="flex flex-wrap items-start gap-5">
        <div className="flex min-w-0 flex-[999_1_600px] flex-col gap-5">
          {tab === 'basics' ? (
            <>
              <Card className="flex flex-col gap-5 p-6">
                <div className="grid gap-5 sm:grid-cols-2">
                  <Input
                    label={t('basics.name')}
                    value={draft.name}
                    maxLength={80}
                    onChange={(e) => update({ name: e.target.value })}
                  />
                  <Input
                    label={t('basics.project')}
                    mono
                    value={draft.projectPath}
                    placeholder="group/project"
                    helperText={t('basics.projectHelp')}
                    onChange={(e) => update({ projectPath: e.target.value })}
                  />
                </div>
                <RadioCardGroup<GitProvider>
                  legend={t('basics.provider')}
                  name="git-provider"
                  value={draft.provider}
                  onChange={(provider) =>
                    update({
                      provider,
                      origin:
                        provider === 'gitea'
                          ? (gitea.data?.instances[0]?.origin ?? '')
                          : ORIGINS[provider],
                      tokenSecretId: '',
                    })
                  }
                  options={[
                    {
                      value: 'gitlab',
                      title: 'GitLab',
                      description: t('basics.gitlab'),
                    },
                    {
                      value: 'github',
                      title: 'GitHub',
                      description: t('basics.github'),
                    },
                    {
                      value: 'gitea',
                      title: 'Gitea',
                      description: t('basics.gitea'),
                    },
                  ]}
                />
                <div className="grid gap-5 sm:grid-cols-2">
                  <Select
                    label={t('basics.origin')}
                    mono
                    value={draft.origin}
                    onChange={(e) =>
                      update({ origin: e.target.value, tokenSecretId: '' })
                    }
                  >
                    {origins.length === 0 ? (
                      <option value="">{t('basics.noOrigin')}</option>
                    ) : null}
                    {origins.map((o) => (
                      <option key={o.origin} value={o.origin}>
                        {o.origin.replace(':443', '')}
                      </option>
                    ))}
                  </Select>
                  <Select
                    label={t('basics.token')}
                    value={draft.tokenSecretId}
                    disabled={!admin}
                    helperText={tokenHelp}
                    onChange={(e) => update({ tokenSecretId: e.target.value })}
                  >
                    <option value="">
                      {admin
                        ? t('basics.noToken')
                        : draft.tokenSecretId
                          ? t('basics.tokenSet')
                          : t('basics.noToken')}
                    </option>
                    {tokens.map((s) => (
                      <option key={s.id} value={s.id}>
                        {s.name} ({s.maskedPreview})
                      </option>
                    ))}
                    {!admin && draft.tokenSecretId ? (
                      <option value={draft.tokenSecretId}>
                        {t('basics.tokenSet')}
                      </option>
                    ) : null}
                  </Select>
                </div>
                {!editing ? (
                  <RadioCardGroup<TemplateKey>
                    legend={t('basics.template')}
                    name="template"
                    value={draft.template}
                    onChange={(template) => {
                      const workflow = templateWorkflow(template, (id) =>
                        t(`template.${id}`),
                      );
                      const used = draft.roles.flatMap((r) =>
                        r.bots.map((b) => b.name),
                      );
                      update({
                        template,
                        steps: workflow.steps,
                        leadKey: workflow.roles[0]?.key ?? '',
                        roles: workflow.roles.map((r) => {
                          const kept = draft.roles.find((x) => x.key === r.key);
                          if (kept) return { ...kept, name: r.name };
                          const name = randomName(used);
                          used.push(name);
                          return {
                            ...r,
                            bots: [{ name, seed: seedFor(name) }],
                          };
                        }),
                      });
                    }}
                    options={(['feature', 'bugfix', 'blank'] as const).map(
                      (value) => ({
                        value,
                        title: t(`templates.${value}.title`),
                        description: t(`templates.${value}.text`),
                      }),
                    )}
                  />
                ) : null}
              </Card>
              <Card className="flex flex-col gap-4 p-6">
                <h2 className="text-[22px] font-black">{t('basics.limits')}</h2>
                <div className="grid gap-5 sm:grid-cols-3">
                  <Input
                    label={t('basics.budget')}
                    type="number"
                    min={0}
                    step="0.01"
                    value={draft.budget}
                    helperText={t('basics.budgetHelp')}
                    onChange={(e) => update({ budget: e.target.value })}
                  />
                  <Input
                    label={t('basics.hours')}
                    type="number"
                    min={1}
                    max={168}
                    value={draft.hours}
                    helperText={t('basics.hoursHelp')}
                    onChange={(e) => update({ hours: e.target.value })}
                  />
                  <Input
                    label={t('basics.parallel')}
                    type="number"
                    min={1}
                    max={20}
                    value={draft.parallel}
                    helperText={t('basics.parallelHelp')}
                    onChange={(e) => update({ parallel: e.target.value })}
                  />
                </div>
              </Card>
              {editing ? pickup : null}
            </>
          ) : null}
          {tab === 'team' ? (
            <WizardTeam
              draft={draft}
              setDraft={setDraft}
              editing={editing}
              userId={userId}
              bots={bots.data?.bots ?? []}
              members={members.data?.members ?? []}
              prices={prices.data?.prices ?? []}
              roleTemplates={roleTemplates.data?.templates ?? []}
            />
          ) : null}
          {tab === 'steps' ? (
            <WizardSteps
              draft={draft}
              setDraft={setDraft}
              provider={draft.provider}
            />
          ) : null}
          {tab === 'start' ? (
            <>
              <Card className="flex flex-col gap-4 p-6">
                <h2 className="text-[22px] font-black">
                  {t('start.issueTitle')}
                </h2>
                <Input
                  label={t('start.issue')}
                  type="number"
                  min={1}
                  value={draft.issue}
                  helperText={
                    tokenMissing
                      ? t('start.issueNeedsToken')
                      : t('start.issueHelp')
                  }
                  disabled={tokenMissing}
                  onChange={(e) => update({ issue: e.target.value })}
                />
              </Card>
              {pickup}
              <Card className="flex flex-col gap-3 p-6">
                <h2 className="text-[22px] font-black">{t('start.ready')}</h2>
                <ul className="flex flex-col gap-2.5 text-[15px]">
                  {[
                    {
                      ok: problems.length === 0,
                      text:
                        problems.length === 0
                          ? t('start.checkComplete')
                          : problems.join(' '),
                    },
                    {
                      ok: !tokenMissing,
                      text: tokenMissing
                        ? t('start.checkToken')
                        : t('start.checkTokenOk', { host }),
                    },
                    { ok: true, text: t('start.checkMerge') },
                    {
                      ok: totalBots <= 4,
                      text: t('start.checkConcurrency', { bots: totalBots }),
                    },
                  ].map((c) => (
                    <li key={c.text} className="flex items-start gap-3">
                      <span
                        aria-hidden="true"
                        className={`mt-0.5 grid h-6 w-6 shrink-0 place-items-center rounded-xs text-[14px] font-black ${c.ok ? 'bg-mint text-dark' : 'bg-amber-tint text-amber'}`}
                      >
                        {c.ok ? '✓' : '!'}
                      </span>
                      <span>
                        <span className="sr-only">
                          {c.ok ? t('start.ok') : t('start.attention')}:{' '}
                        </span>
                        {c.text}
                      </span>
                    </li>
                  ))}
                </ul>
              </Card>
            </>
          ) : null}
          {error ? <Alert title={t('saveFailed')}>{error}</Alert> : null}
          <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg bg-dark px-5 py-4 text-on-dark">
            <span className="text-[15px]">
              {editing
                ? t('footEdit')
                : index < tabs.length - 1
                  ? t('footNothingYet')
                  : t('footCreate', { bots: newBots.length })}
            </span>
            <span className="flex flex-wrap gap-2.5">
              {index > 0 ? (
                <Button
                  variant="secondary"
                  onClick={() => setTab(tabs[index - 1] ?? 'basics')}
                >
                  {t('back')}
                </Button>
              ) : null}
              {index < tabs.length - 1 ? (
                <Button
                  variant="onDark"
                  arrow
                  onClick={() => setTab(tabs[index + 1] ?? 'basics')}
                >
                  {t(`tab.${tabs[index + 1] ?? 'basics'}`)}
                </Button>
              ) : null}
              {index === tabs.length - 1 || editing ? (
                <Button
                  variant="onDark"
                  disabled={busy}
                  onClick={() => void save()}
                >
                  {busy
                    ? t('saving')
                    : editing
                      ? t('saveLine')
                      : t('createLine')}
                </Button>
              ) : null}
            </span>
          </div>
        </div>
        <aside
          aria-label={t('summary')}
          className="flex min-w-0 flex-[1_1_290px] flex-col gap-4 rounded-lg border border-line bg-paper p-5 shadow-card"
        >
          <div>
            <Eyebrow>{t('yourLine')}</Eyebrow>
            <h2 className="mt-1 break-words text-[22px] font-black">
              {draft.name || t('defaultName')}
            </h2>
          </div>
          <div className="flex flex-col gap-1 text-[14px]">
            <h3 className="text-[15px] font-black">
              {t('botCount', { count: totalBots })}
            </h3>
            {draft.roles.map((r) => (
              <p key={r.key} className="flex justify-between gap-2">
                <span>{r.name}</span>
                <span className="text-muted">
                  {r.bots.map((b) => b.name).join(', ')}
                </span>
              </p>
            ))}
          </div>
          <div className="border-t border-line pt-4 text-[14px]">
            <h3 className="text-[15px] font-black">{t('groupChat')}</h3>
            <p className="break-words font-mono text-[13px]">
              #{chatName(draft.name)}
            </p>
          </div>
          <div className="border-t border-line pt-4 text-[14px]">
            <h3 className="text-[15px] font-black">
              {t('stepCount', { count: draft.steps.length })}
            </h3>
            <ol className="mt-2 flex flex-col gap-2">
              {draft.steps.map((s, i) => (
                <li key={s.key} className="flex gap-2.5">
                  <span className="grid h-[22px] w-[22px] shrink-0 place-items-center rounded-xs bg-mint-soft text-[12px] font-black text-green-600">
                    {i + 1}
                  </span>
                  <span>
                    <strong>{s.name}</strong>
                    <span className="block text-muted">
                      {t('gateCount', { count: s.gates.length })}
                    </span>
                  </span>
                </li>
              ))}
            </ol>
          </div>
        </aside>
      </div>
    </div>
  );
}
