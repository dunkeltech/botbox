// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useQuery, useQueryClient } from '@tanstack/react-query';

import { requestJson } from '@/lib/api-client';
import type { WorkspaceRole } from '@/types/api';
import type { components } from '@/types/openapi.gen';

type Schemas = components['schemas'];
export type BuildLine = Schemas['BuildLine'];
export type BuildLineStep = Schemas['BuildLineStep'];
export type BuildLineGate = Schemas['BuildLineGate'];
export type BuildLineGateType = Schemas['BuildLineGateType'];
export type BuildRun = Schemas['BuildRun'];
export type BuildRunSummary = Schemas['BuildRunSummary'];
export type BuildRunStatus = Schemas['BuildRunStatus'];
export type BuildRunWaitReason = Schemas['BuildRunWaitReason'];
export type GitIssue = Schemas['GitIssue'];
export type CreateBuildLineRequest = Schemas['CreateBuildLineRequest'];
export type UpdateBuildLineRequest = Schemas['UpdateBuildLineRequest'];
export type ChatMessageBuildCard = Schemas['ChatMessageBuildCard'];
export type GitProvider = BuildLine['gitProvider'];

/** URL of a workspace API path. */
export function workspaceURL(workspaceId: string, path: string): string {
  return `/api/workspaces/${encodeURIComponent(workspaceId)}${path}`;
}

/** Build lines of the workspace. */
export function useBuildLines(workspaceId: string) {
  return useQuery({
    queryKey: ['build-lines', workspaceId],
    queryFn: () =>
      requestJson<{ lines: BuildLine[] }>(
        workspaceURL(workspaceId, '/build-lines'),
      ),
  });
}

/** One build line. Disabled without an ID. */
export function useBuildLine(workspaceId: string, lineId: string | null) {
  return useQuery({
    queryKey: ['build-lines', workspaceId, lineId],
    enabled: lineId !== null,
    queryFn: () =>
      requestJson<BuildLine>(
        workspaceURL(
          workspaceId,
          `/build-lines/${encodeURIComponent(lineId ?? '')}`,
        ),
      ),
  });
}

/** Runs of the workspace, newest first. Bots move them on in the background. */
export function useBuildRuns(workspaceId: string) {
  return useQuery({
    queryKey: ['build-runs', workspaceId],
    queryFn: () =>
      requestJson<{ runs: BuildRunSummary[] }>(
        workspaceURL(workspaceId, '/build-runs'),
      ),
    refetchInterval: 10000,
  });
}

/** One run. It changes while bots work, so it polls. */
export function useBuildRun(workspaceId: string, runId: string | null) {
  return useQuery({
    queryKey: ['build-runs', workspaceId, runId],
    enabled: runId !== null,
    queryFn: () =>
      requestJson<BuildRun>(
        workspaceURL(
          workspaceId,
          `/build-runs/${encodeURIComponent(runId ?? '')}`,
        ),
      ),
    refetchInterval: 5000,
  });
}

/** Open issues of a line's repository, read with the line's token. */
export function useLineIssues(
  workspaceId: string,
  lineId: string,
  query: string,
  enabled: boolean,
) {
  return useQuery({
    queryKey: ['build-lines', workspaceId, lineId, 'issues', query],
    enabled,
    queryFn: () =>
      requestJson<{ issues: GitIssue[] }>(
        workspaceURL(
          workspaceId,
          `/build-lines/${encodeURIComponent(lineId)}/issues${query.trim() ? `?q=${encodeURIComponent(query.trim())}` : ''}`,
        ),
      ),
    retry: false,
  });
}

/** Reloads lines and runs after a change. */
export function useBuildsRefresh(workspaceId: string) {
  const client = useQueryClient();
  return () =>
    Promise.all([
      client.invalidateQueries({ queryKey: ['build-lines', workspaceId] }),
      client.invalidateQueries({ queryKey: ['build-runs', workspaceId] }),
    ]);
}

/** Starts a run for an issue. */
export function startRun(
  workspaceId: string,
  lineId: string,
  issueNumber: number,
): Promise<BuildRun> {
  return requestJson<BuildRun>(
    workspaceURL(
      workspaceId,
      `/build-lines/${encodeURIComponent(lineId)}/runs`,
    ),
    { method: 'POST', body: { issueNumber } },
  );
}

/** Posts an action of a run, such as cancel or an answer. */
export function runAction(
  workspaceId: string,
  runId: string,
  path: string,
  body: unknown = {},
): Promise<void> {
  return requestJson<undefined>(
    workspaceURL(
      workspaceId,
      `/build-runs/${encodeURIComponent(runId)}${path}`,
    ),
    { method: 'POST', body },
  ).then(() => undefined);
}

/** Owners and admins manage every line, members only their own. */
export function canManageLine(
  role: WorkspaceRole | undefined,
  line: Pick<BuildLine, 'createdByUserId'>,
  userId: string | undefined,
): boolean {
  return (
    role === 'owner' ||
    role === 'admin' ||
    (role === 'member' && !!userId && line.createdByUserId === userId)
  );
}

/** A run that a person still has to look at. */
export function needsPerson(run: Pick<BuildRunSummary, 'status'>): boolean {
  return run.status === 'waiting';
}

export function isActive(run: Pick<BuildRunSummary, 'status'>): boolean {
  return (
    run.status === 'queued' ||
    run.status === 'running' ||
    run.status === 'waiting'
  );
}

/** Gates that read the merge request. */
export const MR_GATES: ReadonlySet<BuildLineGateType> = new Set([
  'merge_request_open',
  'ci_jobs',
  'coverage',
  'diff_size',
  'protected_paths',
  'bot_review',
  'criteria_evidence',
]);

/** All gate types in the order the picker shows them. */
export const GATE_TYPES: readonly BuildLineGateType[] = [
  'criteria_complete',
  'human_approval',
  'merge_request_open',
  'ci_jobs',
  'coverage',
  'diff_size',
  'protected_paths',
  'bot_review',
  'criteria_evidence',
];

/** Who decides a gate, for the chip next to it. */
export function gateChecker(
  type: BuildLineGateType,
): 'botbox' | 'gitHost' | 'ci' | 'bot' | 'person' {
  switch (type) {
    case 'criteria_complete':
      return 'botbox';
    case 'merge_request_open':
    case 'diff_size':
    case 'protected_paths':
      return 'gitHost';
    case 'ci_jobs':
    case 'coverage':
      return 'ci';
    case 'bot_review':
    case 'criteria_evidence':
      return 'bot';
    case 'human_approval':
      return 'person';
  }
}

/** A gate with the default settings of its type. */
export function newGate(type: BuildLineGateType): BuildLineGate {
  switch (type) {
    case 'ci_jobs':
      return { type, jobs: ['test'] };
    case 'coverage':
      return { type, minPercent: 80 };
    case 'diff_size':
      return { type, maxLines: 600 };
    case 'protected_paths':
      return { type, paths: ['.gitlab-ci.yml'] };
    default:
      return { type };
  }
}

export type TemplateKey = 'feature' | 'bugfix' | 'blank';

export interface DraftRole {
  key: string;
  name: string;
  roleTemplateId: string;
}

/** Roles and steps of a workflow template from the design (ADR-0070). */
export function templateWorkflow(
  key: TemplateKey,
  copy: (id: string) => string,
): { roles: DraftRole[]; steps: BuildLineStep[] } {
  const role = (k: string): DraftRole => ({
    key: k,
    name: copy(`role.${k}`),
    roleTemplateId: '',
  });
  if (key === 'blank') {
    return {
      roles: [role('developer')],
      steps: [
        {
          key: 'work',
          name: copy('step.work'),
          kind: 'bot',
          role: 'developer',
          instructions: copy('instructions.work'),
          gates: [],
          onFail: 'work',
          maxAttempts: 3,
        },
      ],
    };
  }
  const review: BuildLineStep = {
    key: 'review',
    name: copy('step.review'),
    kind: 'bot',
    role: 'reviewer',
    instructions: copy('instructions.review'),
    gates: [{ type: 'bot_review' }, { type: 'criteria_evidence' }],
    onFail: 'build',
    maxAttempts: 3,
  };
  const merge: BuildLineStep = {
    key: 'merge',
    name: copy('step.merge'),
    kind: 'merge',
    instructions: '',
    gates: [{ type: 'human_approval' }],
    onFail: 'build',
    maxAttempts: 1,
  };
  const build: BuildLineStep = {
    key: 'build',
    name: copy('step.build'),
    kind: 'bot',
    role: 'developer',
    instructions: copy('instructions.build'),
    gates: [
      { type: 'merge_request_open' },
      { type: 'ci_jobs', jobs: ['test'] },
      { type: 'protected_paths', paths: ['.gitlab-ci.yml'] },
    ],
    onFail: 'build',
    maxAttempts: 3,
  };
  const roles = [role('lead'), role('developer'), role('reviewer')];
  if (key === 'bugfix') {
    return {
      roles,
      steps: [
        {
          key: 'reproduce',
          name: copy('step.reproduce'),
          kind: 'bot',
          role: 'lead',
          instructions: copy('instructions.reproduce'),
          gates: [{ type: 'criteria_complete' }],
          onFail: 'reproduce',
          maxAttempts: 2,
        },
        {
          ...build,
          name: copy('step.fix'),
          instructions: copy('instructions.fix'),
        },
        review,
        merge,
      ],
    };
  }
  return {
    roles,
    steps: [
      {
        key: 'plan',
        name: copy('step.plan'),
        kind: 'bot',
        role: 'lead',
        instructions: copy('instructions.plan'),
        gates: [{ type: 'criteria_complete' }, { type: 'human_approval' }],
        onFail: 'plan',
        maxAttempts: 2,
      },
      build,
      review,
      merge,
    ],
  };
}

const NAMES = [
  'Ferrit',
  'Nimbus',
  'Kobold',
  'Quarz',
  'Tilda',
  'Orbit',
  'Pixel',
  'Mira',
  'Bolzen',
  'Juno',
  'Krypton',
  'Lotte',
  'Vektor',
  'Flux',
  'Saphir',
  'Edda',
  'Turbo',
  'Wilma',
  'Zunder',
  'Okto',
];

/** A random bot name that the team does not use yet. */
export function randomName(
  used: readonly string[],
  random = Math.random,
): string {
  const free = NAMES.filter((name) => !used.includes(name));
  const pool = free.length > 0 ? free : NAMES;
  return pool[Math.floor(random() * pool.length)] ?? 'Bot';
}

/** An avatar seed for a new bot, which the API accepts as [a-z0-9-]. */
export function seedFor(name: string, random = Math.random): string {
  const slug =
    name
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, '-')
      .replace(/^-|-$/g, '') || 'bot';
  return `${slug.slice(0, 40)}-${Math.floor(random() * 0xffff)
    .toString(16)
    .padStart(4, '0')}`;
}

/** A step key that the line does not use yet. */
export function newStepKey(used: readonly string[]): string {
  for (let i = used.length + 1; ; i++) {
    const key = `step-${i}`;
    if (!used.includes(key)) return key;
  }
}

/** Chat name as the API derives it, such as feature-delivery. */
export function chatName(name: string): string {
  return (
    name
      .toLowerCase()
      .split(/[^\p{L}\p{N}]+/u)
      .filter(Boolean)
      .join('-') || 'build-line'
  );
}
