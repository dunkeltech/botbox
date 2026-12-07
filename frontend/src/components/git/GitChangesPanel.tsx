// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { ArrowRight, GitBranch, Maximize2, RefreshCw } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useEffect, useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';

import { mergeBaseBranchCandidates } from '@/components/git/diffParser';
import { fileStatusBadgeStyle } from '@/components/git/GitChangeCard';
import { GitDiffCodeView } from '@/components/git/GitDiffCodeView';
import {
  Alert,
  BotAvatar,
  Button,
  SegmentedControl,
  Select,
} from '@/components/ui';
import {
  ApiClientError,
  getBotGitChanges,
  listBotGitRepos,
} from '@/lib/api-client';
import type { components } from '@/types/openapi.gen';

type GitChangesScope = components['schemas']['GitChangesScope'];
type GitChangesResponse = components['schemas']['GitChangesResponse'];
type GitFileSummary = components['schemas']['GitFileSummary'];
type GitRepoSummary = components['schemas']['GitRepoSummary'];

export interface GitInspectSelection {
  botId: string;
  snapshotId?: string | null;
  repoPath?: string | null;
  baseRef?: string | null;
  filePath?: string | null;
  scope?: GitChangesScope;
}

/**
 * Shared Git changes inspector panel rendered in two layouts:
 * - `workspace`: wide panel for the Bot Workspace `Changes` tab
 * - `inspector`: compact 340px panel for the Team Chat right aside
 */
export function GitChangesPanel({
  workspaceId,
  botId,
  botName,
  botAvatarSeed,
  sandboxRunning,
  variant = 'workspace',
  selection,
  onSelectFile,
  onExpandDiff,
}: {
  workspaceId: string;
  botId: string;
  botName: string;
  botAvatarSeed: string;
  sandboxRunning: boolean;
  variant?: 'workspace' | 'inspector';
  selection?: GitInspectSelection | null;
  onSelectFile?: (filePath: string) => void;
  onExpandDiff?: (opts: {
    scope: GitChangesScope;
    mode: 'unified' | 'split';
    repoPath?: string;
    baseRef?: string;
    snapshotId?: string | null;
    filePath?: string | null;
  }) => void;
}) {
  const t = useTranslations('gitChanges');
  const [scope, setScope] = useState<GitChangesScope>(
    selection?.snapshotId ? 'turn' : (selection?.scope ?? 'working_tree'),
  );
  const [mode, setMode] = useState<'unified' | 'split'>('unified');
  const [selectedRepo, setSelectedRepo] = useState<string>(
    selection?.repoPath ?? '',
  );
  const [selectedBaseRef, setSelectedBaseRef] = useState<string>(
    selection?.baseRef ?? '',
  );
  const [selectedFilePath, setSelectedFilePath] = useState<string>(
    selection?.filePath ?? '',
  );

  // Sync incoming selection changes (e.g. clicking another GitChangeCard in chat).
  useEffect(() => {
    if (!selection) return;
    if (selection.scope) {
      setScope(selection.scope);
    } else if (selection.snapshotId) {
      setScope('turn');
    }
    if (selection.repoPath) {
      setSelectedRepo(selection.repoPath);
      setSelectedBaseRef(selection.baseRef ?? '');
    } else if (selection.baseRef !== undefined) {
      setSelectedBaseRef(selection.baseRef ?? '');
    }
    if (selection.filePath) {
      setSelectedFilePath(selection.filePath);
    }
  }, [
    selection,
    selection?.snapshotId,
    selection?.repoPath,
    selection?.baseRef,
    selection?.filePath,
    selection?.scope,
  ]);

  const activeSnapshotId = selection?.snapshotId ?? null;
  const effectiveScope: GitChangesScope =
    scope === 'turn' && !activeSnapshotId ? 'working_tree' : scope;

  const reposQuery = useQuery({
    queryKey: ['bot-git-repos', workspaceId, botId],
    enabled: sandboxRunning && !!botId,
    queryFn: () => listBotGitRepos(workspaceId, botId),
    retry: false,
  });

  const repos: GitRepoSummary[] = useMemo(
    () => reposQuery.data?.repos ?? [],
    [reposQuery.data?.repos],
  );

  const activeRepoPath = useMemo(() => {
    if (selectedRepo) return selectedRepo;
    if (selection?.repoPath) return selection.repoPath;
    return repos[0]?.path ?? '';
  }, [selectedRepo, selection?.repoPath, repos]);

  const activeRepo = useMemo(
    () => repos.find((r) => r.path === activeRepoPath) ?? repos[0],
    [repos, activeRepoPath],
  );

  const canFetchChanges =
    Boolean(botId) &&
    (effectiveScope === 'turn' ? Boolean(activeSnapshotId) : sandboxRunning);

  const changesQuery = useQuery({
    queryKey: [
      'bot-git-changes',
      workspaceId,
      botId,
      effectiveScope,
      effectiveScope === 'turn' ? activeSnapshotId : activeRepoPath,
      effectiveScope === 'branch' ? selectedBaseRef : '',
    ],
    enabled: canFetchChanges,
    queryFn: () =>
      getBotGitChanges(workspaceId, botId, {
        scope: effectiveScope,
        snapshotId:
          effectiveScope === 'turn'
            ? (activeSnapshotId ?? undefined)
            : undefined,
        repo:
          effectiveScope !== 'turn' && activeRepoPath
            ? activeRepoPath
            : undefined,
        ...(effectiveScope === 'branch' && selectedBaseRef
          ? { baseRef: selectedBaseRef }
          : {}),
      }),
    retry: false,
  });

  const changes: GitChangesResponse | undefined = changesQuery.data;
  const availableBranches = useMemo(
    () =>
      mergeBaseBranchCandidates(
        activeRepo?.branches,
        changes?.availableBaseRefs,
        [selectedBaseRef, changes?.baseRef],
      ),
    [
      activeRepo?.branches,
      changes?.availableBaseRefs,
      selectedBaseRef,
      changes?.baseRef,
    ],
  );
  const activeBaseRef =
    selectedBaseRef || changes?.baseRef || availableBranches[0] || '';
  const files: GitFileSummary[] = useMemo(
    () => changes?.files ?? [],
    [changes?.files],
  );

  const activeFile: GitFileSummary | null = useMemo(() => {
    if (files.length === 0) return null;
    return files.find((f) => f.path === selectedFilePath) ?? files[0] ?? null;
  }, [files, selectedFilePath]);

  const handleChooseFile = (filePath: string) => {
    setSelectedFilePath(filePath);
    onSelectFile?.(filePath);
  };

  const scopeOptions = useMemo(() => {
    const opts: Array<{ value: GitChangesScope; label: string }> = [];
    if (activeSnapshotId) {
      opts.push({ value: 'turn', label: t('scopeTurn') });
    }
    opts.push({ value: 'working_tree', label: t('scopeWorkingTree') });
    const branchRef = selectedBaseRef || changes?.baseRef;
    opts.push({
      value: 'branch',
      label:
        effectiveScope === 'branch'
          ? t('scopeBranchShort')
          : branchRef
            ? t('scopeBranchRef', { ref: branchRef })
            : t('scopeBranch'),
    });
    return opts;
  }, [activeSnapshotId, effectiveScope, selectedBaseRef, changes?.baseRef, t]);

  const isStoppedLive = !sandboxRunning && effectiveScope !== 'turn';
  const queryErr = changesQuery.error ?? reposQuery.error;
  const isStoppedErr =
    queryErr instanceof ApiClientError &&
    queryErr.code === 'environment.not_running';

  const currentRepoName =
    changes?.repoName ||
    repos.find((r) => r.path === activeRepoPath)?.name ||
    '';

  return (
    <div className="flex min-h-0 flex-1 flex-col gap-3">
      {variant === 'inspector' ? (
        <div className="flex flex-col gap-2.5">
          <div className="flex items-center justify-between gap-2 rounded-md border border-line bg-paper p-2.5">
            <div className="flex min-w-0 items-center gap-2.5">
              <BotAvatar seed={botAvatarSeed} size={28} decorative />
              <div className="min-w-0">
                <p className="truncate font-mono text-[13px] font-bold text-ink">
                  {currentRepoName
                    ? `${botName} · ${currentRepoName}`
                    : botName}
                </p>
                {changes?.branch ? (
                  <span className="mt-0.5 inline-flex items-center gap-1 rounded-xs border border-line bg-paper-2 px-1.5 py-0.5 font-mono text-[11px] text-ink-2">
                    <GitBranch
                      className="h-3 w-3 text-green-600"
                      aria-hidden="true"
                    />
                    {changes.branch}
                  </span>
                ) : null}
              </div>
            </div>
            {repos.length > 1 && effectiveScope !== 'turn' ? (
              <Select
                label={t('repoLabel')}
                hideLabel
                value={activeRepoPath}
                onChange={(event) => {
                  setSelectedRepo(event.target.value);
                  setSelectedBaseRef('');
                }}
                className="h-9 max-w-[140px] text-[12px]"
              >
                {repos.map((repo) => (
                  <option key={repo.path} value={repo.path}>
                    {repo.name}
                  </option>
                ))}
              </Select>
            ) : null}
          </div>

          <SegmentedControl
            ariaLabel={t('scopeLabel')}
            size="sm"
            value={effectiveScope}
            onChange={(next) => setScope(next)}
            options={scopeOptions}
            className="w-full justify-between"
          />

          {effectiveScope === 'branch' && availableBranches.length > 0 ? (
            <Select
              label={t('baseBranchLabel')}
              hideLabel
              value={activeBaseRef}
              onChange={(event) => setSelectedBaseRef(event.target.value)}
              className="h-10 w-full font-mono text-[12px]"
            >
              {availableBranches.map((branch) => (
                <option key={branch} value={branch}>
                  {t('baseBranchOption', { ref: branch })}
                </option>
              ))}
            </Select>
          ) : null}
        </div>
      ) : (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex flex-wrap items-center gap-2">
            {repos.length > 0 && effectiveScope !== 'turn' ? (
              <Select
                label={t('repoLabel')}
                hideLabel
                value={activeRepoPath}
                onChange={(event) => {
                  setSelectedRepo(event.target.value);
                  setSelectedBaseRef('');
                }}
                className="min-h-[44px] w-auto min-w-[180px] font-mono text-[13px]"
              >
                {repos.map((repo) => (
                  <option key={repo.path} value={repo.path}>
                    {repos.length > 1
                      ? t('repoSelectMulti', {
                          name: repo.name,
                          count: repos.length,
                        })
                      : t('repoSelect', { name: repo.name })}
                  </option>
                ))}
              </Select>
            ) : currentRepoName ? (
              <span className="inline-flex min-h-[44px] items-center gap-1.5 rounded-sm border border-line bg-paper-2 px-3 font-mono text-[13px] font-bold text-ink">
                <GitBranch
                  className="h-4 w-4 text-green-600"
                  aria-hidden="true"
                />
                <span>{currentRepoName}</span>
                {changes?.branch ? (
                  <span className="text-muted">· {changes.branch}</span>
                ) : null}
              </span>
            ) : null}

            <SegmentedControl
              ariaLabel={t('scopeLabel')}
              value={effectiveScope}
              onChange={(next) => setScope(next)}
              options={scopeOptions}
            />

            {effectiveScope === 'branch' && availableBranches.length > 0 ? (
              <Select
                label={t('baseBranchLabel')}
                hideLabel
                value={activeBaseRef}
                onChange={(event) => setSelectedBaseRef(event.target.value)}
                className="min-h-[44px] w-auto min-w-[160px] font-mono text-[13px]"
              >
                {availableBranches.map((branch) => (
                  <option key={branch} value={branch}>
                    {t('baseBranchOption', { ref: branch })}
                  </option>
                ))}
              </Select>
            ) : null}
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <SegmentedControl
              ariaLabel={t('modeLabel')}
              value={mode}
              onChange={(next) => setMode(next)}
              options={[
                { value: 'unified', label: t('modeUnified') },
                { value: 'split', label: t('modeSplit') },
              ]}
            />
            <button
              type="button"
              aria-label={t('refresh')}
              onClick={() => {
                void reposQuery.refetch();
                void changesQuery.refetch();
              }}
              className="inline-flex h-11 w-11 items-center justify-center rounded-sm border border-line bg-paper text-ink-2 transition hover:bg-paper-2 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
            >
              <RefreshCw className="h-4 w-4" aria-hidden="true" />
            </button>
            {onExpandDiff ? (
              <Button
                type="button"
                variant="secondary"
                onClick={() =>
                  onExpandDiff({
                    scope: effectiveScope,
                    mode,
                    repoPath: activeRepoPath || changes?.repoPath,
                    baseRef:
                      effectiveScope === 'branch'
                        ? selectedBaseRef || changes?.baseRef || undefined
                        : undefined,
                    snapshotId: activeSnapshotId,
                    filePath: activeFile?.path ?? null,
                  })
                }
              >
                <Maximize2 className="h-4 w-4 shrink-0" aria-hidden="true" />
                <span>{t('expandDiff')}</span>
              </Button>
            ) : null}
          </div>
        </div>
      )}

      {!sandboxRunning && effectiveScope === 'turn' && changes ? (
        <Alert tone="info">{t('sandboxStoppedTurnNotice')}</Alert>
      ) : null}

      {isStoppedLive || isStoppedErr ? (
        <Alert tone="warning">{t('sandboxStoppedLive')}</Alert>
      ) : queryErr ? (
        <Alert tone="warning">{t('loadError')}</Alert>
      ) : changesQuery.isLoading || (sandboxRunning && reposQuery.isLoading) ? (
        <div className="rounded-md border border-line bg-paper-2 p-4 text-[14px] text-muted">
          {t('loading')}
        </div>
      ) : effectiveScope !== 'turn' &&
        reposQuery.isSuccess &&
        repos.length === 0 ? (
        <div className="rounded-md border border-line bg-paper-2 p-4 text-[14px] text-muted">
          {t('noRepos')}
        </div>
      ) : files.length === 0 ? (
        <div className="rounded-md border border-line bg-paper-2 p-4 text-[14px] text-muted">
          {t('emptyFiles')}
        </div>
      ) : (
        <>
          {variant === 'workspace' ? (
            <div className="flex flex-wrap gap-1.5">
              {files.map((file) => {
                const active = activeFile?.path === file.path;
                return (
                  <button
                    key={file.path}
                    type="button"
                    aria-pressed={active}
                    onClick={() => handleChooseFile(file.path)}
                    className={`inline-flex min-h-[44px] items-center gap-2 rounded-sm border px-3 font-mono text-[12px] transition focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green ${
                      active
                        ? 'border-green bg-mint-soft font-bold text-ink'
                        : 'border-line bg-paper-2 text-ink-2 hover:border-line-strong hover:bg-paper'
                    }`}
                  >
                    <span
                      className={`rounded-xs px-1.5 py-0.5 text-[11px] font-bold ${fileStatusBadgeStyle(file.status)}`}
                    >
                      {t(`statusShort.${file.status}`)}
                    </span>
                    <span className="max-w-[220px] truncate">{file.path}</span>
                    {file.additions > 0 ? (
                      <span className="text-green-600">+{file.additions}</span>
                    ) : null}
                    {file.deletions > 0 ? (
                      <span className="text-amber">−{file.deletions}</span>
                    ) : null}
                  </button>
                );
              })}
            </div>
          ) : (
            <ul className="flex max-h-48 flex-col gap-1 overflow-y-auto rounded-md border border-line bg-paper p-1.5">
              {files.map((file) => {
                const active = activeFile?.path === file.path;
                return (
                  <li key={file.path}>
                    <button
                      type="button"
                      aria-pressed={active}
                      onClick={() => handleChooseFile(file.path)}
                      className={`flex min-h-[44px] w-full items-center justify-between gap-2 rounded-xs px-2.5 py-1.5 text-left transition focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green ${
                        active
                          ? 'border-l-[3px] border-l-green bg-mint-soft font-bold text-ink'
                          : 'hover:bg-paper-2 text-ink-2'
                      }`}
                    >
                      <span className="flex min-w-0 items-center gap-2">
                        <span
                          className={`inline-flex h-5 min-w-5 shrink-0 items-center justify-center rounded-xs px-1 font-mono text-[11px] font-bold ${fileStatusBadgeStyle(file.status)}`}
                        >
                          {t(`statusShort.${file.status}`)}
                        </span>
                        <span className="truncate font-mono text-[12px]">
                          {file.path}
                        </span>
                      </span>
                      <span className="shrink-0 font-mono text-[12px] font-bold">
                        {file.additions > 0 ? (
                          <span className="text-green-600">
                            +{file.additions}
                          </span>
                        ) : null}
                        {file.deletions > 0 ? (
                          <span className="ml-1 text-amber">
                            −{file.deletions}
                          </span>
                        ) : null}
                      </span>
                    </button>
                  </li>
                );
              })}
            </ul>
          )}

          <div className="min-h-0 flex-1 overflow-y-auto">
            <GitDiffCodeView
              diffText={changes?.diffText ?? ''}
              selectedFile={activeFile}
              mode={variant === 'inspector' ? 'unified' : mode}
              beforeLabel={
                changes?.baseRef
                  ? t('beforeHeader', { ref: changes.baseRef })
                  : changes?.baseSha
                    ? t('beforeHeader', { ref: changes.baseSha })
                    : t('beforeHeader', { ref: 'HEAD' })
              }
              afterLabel={t('afterHeader', {
                label:
                  effectiveScope === 'turn'
                    ? t('afterTurnSnapshot')
                    : t('afterCurrent'),
              })}
              compact={variant === 'inspector'}
            />
          </div>
        </>
      )}

      {variant === 'inspector' && onExpandDiff ? (
        <Button
          type="button"
          variant="primary"
          className="w-full justify-center"
          onClick={() =>
            onExpandDiff({
              scope: effectiveScope,
              mode: 'split',
              repoPath: activeRepoPath || changes?.repoPath,
              baseRef:
                effectiveScope === 'branch'
                  ? selectedBaseRef || changes?.baseRef || undefined
                  : undefined,
              snapshotId: activeSnapshotId,
              filePath: activeFile?.path ?? null,
            })
          }
        >
          <span>{t('openSplitDiff')}</span>
          <ArrowRight className="h-4 w-4 shrink-0" aria-hidden="true" />
        </Button>
      ) : null}
    </div>
  );
}
