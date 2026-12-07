// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import {
  Check,
  Copy,
  FolderOpen,
  GitBranch,
  Maximize2,
  MessageSquarePlus,
  Minimize2,
  RefreshCw,
  Search,
  ShieldCheck,
  X,
} from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useEffect, useId, useMemo, useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';

import { mergeBaseBranchCandidates } from '@/components/git/diffParser';
import { fileStatusBadgeStyle } from '@/components/git/GitChangeCard';
import { GitDiffCodeView } from '@/components/git/GitDiffCodeView';
import {
  Alert,
  BotAvatar,
  Button,
  Eyebrow,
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
type GitFileStatus = components['schemas']['GitFileStatus'];
type GitFileSummary = components['schemas']['GitFileSummary'];
type GitRepoSummary = components['schemas']['GitRepoSummary'];

type StatusFilter = 'all' | 'modified' | 'added' | 'deleted';

/**
 * Wide side-by-side / unified Git diff viewer modal matching Stitch screen `881ab6fe24bf4e6b8299ab7671ab382c`.
 */
export function GitDiffOverlayModal({
  open,
  workspaceId,
  botId,
  botName,
  botAvatarSeed,
  sandboxRunning,
  canPost = false,
  initialScope = 'working_tree',
  initialMode = 'split',
  initialSnapshotId = null,
  initialRepoPath = '',
  initialBaseRef = '',
  initialFilePath = null,
  onClose,
  onOpenInFiles,
  onAskBotAboutFile,
}: {
  open: boolean;
  workspaceId: string;
  botId: string;
  botName: string;
  botAvatarSeed: string;
  sandboxRunning: boolean;
  canPost?: boolean;
  initialScope?: GitChangesScope;
  initialMode?: 'unified' | 'split';
  initialSnapshotId?: string | null;
  initialRepoPath?: string;
  initialBaseRef?: string;
  initialFilePath?: string | null;
  onClose: () => void;
  onOpenInFiles?: (repoPath: string, filePath: string) => void;
  onAskBotAboutFile?: (repoName: string, filePath: string) => void;
}) {
  const t = useTranslations('gitChanges');
  const titleId = useId();
  const filterInputId = useId();
  const closeButtonRef = useRef<HTMLButtonElement | null>(null);

  const [scope, setScope] = useState<GitChangesScope>(
    initialSnapshotId ? 'turn' : initialScope,
  );
  const [mode, setMode] = useState<'unified' | 'split'>(initialMode);
  const [selectedRepo, setSelectedRepo] = useState<string>(initialRepoPath);
  const [selectedBaseRef, setSelectedBaseRef] =
    useState<string>(initialBaseRef);
  const [selectedFilePath, setSelectedFilePath] = useState<string>(
    initialFilePath ?? '',
  );
  const [searchQuery, setSearchQuery] = useState('');
  const [statusFilter, setStatusFilter] = useState<StatusFilter>('all');
  const [copiedPath, setCopiedPath] = useState(false);
  const [isFullscreen, setIsFullscreen] = useState(false);
  const isFullscreenRef = useRef(false);

  useEffect(() => {
    isFullscreenRef.current = isFullscreen;
  }, [isFullscreen]);

  useEffect(() => {
    if (!open) return;
    setScope(initialSnapshotId ? 'turn' : initialScope);
    setMode(initialMode);
    setSelectedRepo(initialRepoPath);
    setSelectedBaseRef(initialBaseRef);
    setSelectedFilePath(initialFilePath ?? '');
    setSearchQuery('');
    setStatusFilter('all');
    setIsFullscreen(false);
  }, [
    open,
    initialScope,
    initialMode,
    initialSnapshotId,
    initialRepoPath,
    initialBaseRef,
    initialFilePath,
  ]);

  // Trap Escape and restore focus to the invoking control when closing.
  useEffect(() => {
    if (!open) return;
    const previous = document.activeElement as HTMLElement | null;
    closeButtonRef.current?.focus();
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        event.preventDefault();
        if (isFullscreenRef.current) {
          setIsFullscreen(false);
        } else {
          onClose();
        }
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => {
      window.removeEventListener('keydown', onKeyDown);
      previous?.focus?.();
    };
  }, [open, onClose]);

  const effectiveScope: GitChangesScope =
    scope === 'turn' && !initialSnapshotId ? 'working_tree' : scope;

  const reposQuery = useQuery({
    queryKey: ['bot-git-repos', workspaceId, botId],
    enabled: open && sandboxRunning && !!botId,
    queryFn: () => listBotGitRepos(workspaceId, botId),
    retry: false,
  });

  const repos: GitRepoSummary[] = useMemo(
    () => reposQuery.data?.repos ?? [],
    [reposQuery.data?.repos],
  );

  const activeRepoPath = useMemo(() => {
    if (selectedRepo) return selectedRepo;
    if (initialRepoPath) return initialRepoPath;
    return repos[0]?.path ?? '';
  }, [selectedRepo, initialRepoPath, repos]);

  const activeRepo = useMemo(
    () => repos.find((r) => r.path === activeRepoPath) ?? repos[0],
    [repos, activeRepoPath],
  );

  const canFetch =
    open &&
    Boolean(botId) &&
    (effectiveScope === 'turn' ? Boolean(initialSnapshotId) : sandboxRunning);

  const changesQuery = useQuery({
    queryKey: [
      'bot-git-changes',
      workspaceId,
      botId,
      effectiveScope,
      effectiveScope === 'turn' ? initialSnapshotId : activeRepoPath,
      effectiveScope === 'branch' ? selectedBaseRef : '',
    ],
    enabled: canFetch,
    queryFn: () =>
      getBotGitChanges(workspaceId, botId, {
        scope: effectiveScope,
        snapshotId:
          effectiveScope === 'turn'
            ? (initialSnapshotId ?? undefined)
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

  const changes = changesQuery.data;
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
  const allFiles: GitFileSummary[] = useMemo(
    () => changes?.files ?? [],
    [changes?.files],
  );

  const counts = useMemo(() => {
    let modified = 0;
    let added = 0;
    let deleted = 0;
    for (const file of allFiles) {
      if (file.status === 'modified' || file.status === 'renamed')
        modified += 1;
      else if (file.status === 'added' || file.status === 'untracked')
        added += 1;
      else if (file.status === 'deleted') deleted += 1;
    }
    return { all: allFiles.length, modified, added, deleted };
  }, [allFiles]);

  const filteredFiles = useMemo(() => {
    const q = searchQuery.trim().toLowerCase();
    return allFiles.filter((file) => {
      if (
        statusFilter === 'modified' &&
        file.status !== 'modified' &&
        file.status !== 'renamed'
      ) {
        return false;
      }
      if (
        statusFilter === 'added' &&
        file.status !== 'added' &&
        file.status !== 'untracked'
      ) {
        return false;
      }
      if (statusFilter === 'deleted' && file.status !== 'deleted') {
        return false;
      }
      if (q && !file.path.toLowerCase().includes(q)) {
        return false;
      }
      return true;
    });
  }, [allFiles, searchQuery, statusFilter]);

  const groupedTree = useMemo(() => {
    const groups = new Map<string, GitFileSummary[]>();
    for (const file of filteredFiles) {
      const slash = file.path.lastIndexOf('/');
      const dir = slash >= 0 ? `${file.path.slice(0, slash)}/` : '';
      const existing = groups.get(dir) ?? [];
      existing.push(file);
      groups.set(dir, existing);
    }
    return Array.from(groups.entries());
  }, [filteredFiles]);

  const activeFile: GitFileSummary | null = useMemo(() => {
    if (filteredFiles.length > 0) {
      return (
        filteredFiles.find((f) => f.path === selectedFilePath) ??
        filteredFiles[0] ??
        null
      );
    }
    return allFiles[0] ?? null;
  }, [filteredFiles, allFiles, selectedFilePath]);

  if (!open) {
    return null;
  }

  const scopeOptions: Array<{ value: GitChangesScope; label: string }> = [];
  if (initialSnapshotId) {
    scopeOptions.push({ value: 'turn', label: t('scopeTurn') });
  }
  scopeOptions.push({ value: 'working_tree', label: t('scopeWorkingTree') });
  const branchRefForLabel = selectedBaseRef || changes?.baseRef;
  scopeOptions.push({
    value: 'branch',
    label:
      effectiveScope === 'branch'
        ? t('scopeBranchShort')
        : branchRefForLabel
          ? t('scopeBranchRef', { ref: branchRefForLabel })
          : t('scopeBranch'),
  });

  const untrackedOnly = (changes?.untrackedFiles ?? []).filter(
    (u) => !allFiles.some((f) => f.path === u),
  );
  const queryErr = changesQuery.error ?? reposQuery.error;
  const isStoppedLive =
    (!sandboxRunning && effectiveScope !== 'turn') ||
    (queryErr instanceof ApiClientError &&
      queryErr.code === 'environment.not_running');

  const displayRepoName =
    changes?.repoName ||
    repos.find((r) => r.path === activeRepoPath)?.name ||
    'repo';
  const displayRepoPath = changes?.repoPath || activeRepoPath;

  const handleCopyPath = async () => {
    if (
      !activeFile ||
      typeof navigator === 'undefined' ||
      !navigator.clipboard
    ) {
      return;
    }
    try {
      await navigator.clipboard.writeText(
        displayRepoPath
          ? `${displayRepoPath}/${activeFile.path}`
          : activeFile.path,
      );
      setCopiedPath(true);
      window.setTimeout(() => setCopiedPath(false), 1800);
    } catch {
      // Ignore clipboard failures in headless environments.
    }
  };

  return (
    <div
      className={`fixed inset-0 z-50 flex items-center justify-center bg-overlay ${
        isFullscreen ? 'p-0' : 'p-4 sm:p-6'
      }`}
      role="presentation"
      onClick={(event) => {
        if (event.target === event.currentTarget) {
          onClose();
        }
      }}
    >
      <div
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        className={`flex flex-col overflow-hidden bg-paper ${
          isFullscreen
            ? 'h-[100dvh] w-screen max-w-none rounded-none border-0'
            : 'h-[min(90vh,860px)] w-full max-w-[1340px] rounded-lg border border-line shadow-card-hover'
        }`}
      >
        <header className="flex flex-wrap items-center justify-between gap-3 border-b border-line bg-paper px-5 py-3.5">
          <div className="flex min-w-0 flex-wrap items-center gap-3">
            <div>
              <div id={titleId}>
                <Eyebrow>
                  {effectiveScope === 'turn' ? t('turnEyebrow') : t('eyebrow')}
                </Eyebrow>
              </div>
              <div className="mt-1 flex flex-wrap items-center gap-2">
                <BotAvatar seed={botAvatarSeed} size={26} decorative />
                <span className="text-[15px] font-black text-ink">
                  {botName}
                </span>
                <span className="rounded-xs bg-mint-soft px-1.5 py-0.5 text-[11px] font-black uppercase tracking-[0.06em] text-green-600">
                  {t('botBadge')}
                </span>
                {repos.length > 0 && effectiveScope !== 'turn' ? (
                  <Select
                    label={t('repoLabel')}
                    hideLabel
                    value={activeRepoPath}
                    onChange={(event) => {
                      setSelectedRepo(event.target.value);
                      setSelectedBaseRef('');
                    }}
                    className="h-10 w-auto min-w-[180px] font-mono text-[13px]"
                  >
                    {repos.map((repo) => (
                      <option key={repo.path} value={repo.path}>
                        {repo.path}
                      </option>
                    ))}
                  </Select>
                ) : displayRepoPath ? (
                  <span className="rounded-xs border border-line bg-paper-2 px-2.5 py-1 font-mono text-[12px] text-ink">
                    {displayRepoPath}
                  </span>
                ) : null}
                {changes?.branch ? (
                  <span className="inline-flex items-center gap-1 rounded-xs border border-blue-line bg-blue-tint px-2.5 py-1 font-mono text-[12px] text-blue">
                    <GitBranch className="h-3.5 w-3.5" aria-hidden="true" />
                    <span>
                      {changes.headSha
                        ? `${changes.branch} · ${changes.headSha}`
                        : changes.branch}
                    </span>
                  </span>
                ) : null}
              </div>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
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
            <SegmentedControl
              ariaLabel={t('modeLabel')}
              value={mode}
              onChange={(next) => setMode(next)}
              options={[
                { value: 'unified', label: t('modeUnified') },
                { value: 'split', label: t('modeSplit') },
              ]}
            />
            {changes ? (
              <div className="inline-flex min-h-[44px] items-center gap-2 rounded-sm border border-line bg-paper-2 px-3 font-mono text-[13px] font-bold">
                <span className="text-ink-2">
                  {t('filesShortCount', { count: changes.filesChanged })}
                </span>
                <span className="text-green-600">+{changes.additions}</span>
                <span className="text-amber">−{changes.deletions}</span>
              </div>
            ) : null}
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
            <button
              type="button"
              aria-label={isFullscreen ? t('exitFullscreen') : t('fullscreen')}
              aria-pressed={isFullscreen}
              onClick={() => setIsFullscreen((prev) => !prev)}
              className="inline-flex h-11 w-11 items-center justify-center rounded-sm border border-line bg-paper text-ink-2 transition hover:bg-paper-2 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
            >
              {isFullscreen ? (
                <Minimize2 className="h-4 w-4" aria-hidden="true" />
              ) : (
                <Maximize2 className="h-4 w-4" aria-hidden="true" />
              )}
            </button>
            <button
              ref={closeButtonRef}
              type="button"
              aria-label={t('closeLabel')}
              onClick={onClose}
              className="inline-flex min-h-[44px] items-center gap-1.5 rounded-sm border border-line bg-paper px-3.5 text-[14px] font-bold text-ink-2 transition hover:bg-paper-2 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
            >
              <X className="h-4 w-4" aria-hidden="true" />
              <span>{t('close')}</span>
            </button>
          </div>
        </header>

        <div className="flex min-h-0 flex-1 flex-col lg:flex-row">
          <aside className="flex w-full shrink-0 flex-col border-b border-line bg-paper-2 lg:w-[290px] lg:border-b-0 lg:border-r">
            <div className="border-b border-line p-3">
              <div className="relative">
                <label htmlFor={filterInputId} className="sr-only">
                  {t('filterLabel')}
                </label>
                <Search
                  className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted"
                  aria-hidden="true"
                />
                <input
                  id={filterInputId}
                  type="text"
                  value={searchQuery}
                  onChange={(event) => setSearchQuery(event.target.value)}
                  placeholder={t('filterPlaceholder')}
                  className="min-h-[44px] w-full rounded-sm border-[1.5px] border-line-strong bg-paper py-2 pl-9 pr-3.5 text-[14px] text-ink placeholder:text-muted focus-visible:border-green-600 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                />
              </div>

              <div className="mt-2.5 flex flex-wrap gap-1.5">
                {(
                  [
                    ['all', t('filterAll', { count: counts.all })],
                    [
                      'modified',
                      t('filterModified', { count: counts.modified }),
                    ],
                    ['added', t('filterAdded', { count: counts.added })],
                    ['deleted', t('filterDeleted', { count: counts.deleted })],
                  ] as const
                ).map(([key, label]) => {
                  const active = statusFilter === key;
                  return (
                    <button
                      key={key}
                      type="button"
                      aria-pressed={active}
                      onClick={() => setStatusFilter(key)}
                      className={`min-h-[36px] rounded-pill border px-2.5 text-[12px] font-bold transition focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green ${
                        active
                          ? 'border-dark bg-dark text-paper'
                          : 'border-line bg-paper text-ink-2 hover:bg-paper-2'
                      }`}
                    >
                      {label}
                    </button>
                  );
                })}
              </div>
            </div>

            <div className="min-h-0 flex-1 overflow-y-auto p-2.5">
              {groupedTree.length === 0 ? (
                <p className="px-2 py-4 text-[13px] text-muted">
                  {allFiles.length === 0
                    ? t('emptyFiles')
                    : t('emptyFilteredFiles')}
                </p>
              ) : (
                <div className="flex flex-col gap-3">
                  {groupedTree.map(([dir, dirFiles]) => (
                    <div key={dir || '__root__'}>
                      {dir ? (
                        <p className="mb-1 px-2 font-mono text-[12px] font-bold text-muted">
                          {dir}
                        </p>
                      ) : null}
                      <ul className="flex flex-col gap-1">
                        {dirFiles.map((file) => {
                          const active = activeFile?.path === file.path;
                          const shortName = dir
                            ? file.path.slice(dir.length)
                            : file.path;
                          return (
                            <li key={file.path}>
                              <button
                                type="button"
                                aria-pressed={active}
                                onClick={() => setSelectedFilePath(file.path)}
                                className={`flex min-h-[44px] w-full items-center justify-between gap-2 rounded-xs px-2.5 py-1.5 text-left transition focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green ${
                                  active
                                    ? 'border-l-[3px] border-l-green bg-mint-soft font-bold text-ink'
                                    : 'text-ink-2 hover:bg-paper'
                                }`}
                              >
                                <span className="flex min-w-0 items-center gap-2">
                                  <span
                                    className={`inline-flex h-5 min-w-5 shrink-0 items-center justify-center rounded-xs px-1 font-mono text-[11px] font-bold ${fileStatusBadgeStyle(file.status)}`}
                                  >
                                    {t(`statusShort.${file.status}`)}
                                  </span>
                                  <span className="truncate font-mono text-[13px]">
                                    {shortName}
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
                    </div>
                  ))}
                </div>
              )}

              {untrackedOnly.length > 0 ? (
                <div className="mt-4 border-t border-line pt-3">
                  <p className="mb-1.5 px-2 text-[12px] font-bold text-muted">
                    {t('untrackedSection', { count: untrackedOnly.length })}
                  </p>
                  <ul className="flex flex-col gap-1">
                    {untrackedOnly.map((uPath) => (
                      <li
                        key={uPath}
                        className="flex items-center justify-between gap-2 rounded-xs px-2.5 py-1.5 font-mono text-[12px] text-muted"
                      >
                        <span className="truncate">{uPath}</span>
                        <span className="rounded-xs border border-line bg-paper px-1.5 py-0.5 text-[11px]">
                          {t('status.untracked' as GitFileStatus)}
                        </span>
                      </li>
                    ))}
                  </ul>
                </div>
              ) : null}
            </div>

            <div className="border-t border-line bg-paper p-3">
              <p className="flex items-center gap-2 text-[12px] text-muted">
                <ShieldCheck
                  className="h-4 w-4 shrink-0 text-green-600"
                  aria-hidden="true"
                />
                <span>{t('redactionNote')}</span>
              </p>
            </div>
          </aside>

          <main className="flex min-h-0 flex-1 flex-col bg-terminal text-on-dark">
            {activeFile ? (
              <div className="flex flex-wrap items-center justify-between gap-2 border-b border-dark bg-dark-2 px-4 py-2.5">
                <div className="flex min-w-0 flex-wrap items-center gap-2">
                  <span className="truncate font-mono text-[13px] font-bold text-paper">
                    {displayRepoName
                      ? `${displayRepoName}/${activeFile.path}`
                      : activeFile.path}
                  </span>
                  <span
                    className={`rounded-xs px-2 py-0.5 text-[12px] font-bold ${fileStatusBadgeStyle(activeFile.status)}`}
                  >
                    {t(`status.${activeFile.status}`)}
                  </span>
                  <span className="font-mono text-[12px] font-bold text-green-light">
                    +{activeFile.additions}
                  </span>
                  <span className="font-mono text-[12px] font-bold text-amber-on-dark">
                    −{activeFile.deletions}
                  </span>
                </div>

                <div className="flex flex-wrap items-center gap-2">
                  <button
                    type="button"
                    onClick={() => void handleCopyPath()}
                    className="inline-flex min-h-[44px] items-center gap-1.5 rounded-sm border border-paper/25 px-3 text-[13px] font-bold text-on-dark transition hover:bg-dark focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                  >
                    {copiedPath ? (
                      <Check
                        className="h-4 w-4 text-green-light"
                        aria-hidden="true"
                      />
                    ) : (
                      <Copy className="h-4 w-4" aria-hidden="true" />
                    )}
                    <span>{copiedPath ? t('copied') : t('copyPath')}</span>
                  </button>

                  {onOpenInFiles && displayRepoPath ? (
                    <button
                      type="button"
                      onClick={() =>
                        onOpenInFiles(displayRepoPath, activeFile.path)
                      }
                      className="inline-flex min-h-[44px] items-center gap-1.5 rounded-sm border border-paper/25 px-3 text-[13px] font-bold text-on-dark transition hover:bg-dark focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                    >
                      <FolderOpen className="h-4 w-4" aria-hidden="true" />
                      <span>{t('openInFiles')}</span>
                    </button>
                  ) : null}

                  {canPost && onAskBotAboutFile ? (
                    <Button
                      type="button"
                      variant="primary"
                      onClick={() =>
                        onAskBotAboutFile(displayRepoName, activeFile.path)
                      }
                    >
                      <MessageSquarePlus
                        className="h-4 w-4 shrink-0"
                        aria-hidden="true"
                      />
                      <span>{t('askBotAboutFile', { name: botName })}</span>
                    </Button>
                  ) : null}
                </div>
              </div>
            ) : null}

            <div className="min-h-0 flex-1 overflow-y-auto p-4">
              {isStoppedLive ? (
                <Alert tone="warning">{t('sandboxStoppedLive')}</Alert>
              ) : queryErr ? (
                <Alert tone="warning">{t('loadError')}</Alert>
              ) : changesQuery.isLoading ? (
                <p className="text-[14px] text-on-dark-muted">{t('loading')}</p>
              ) : (
                <GitDiffCodeView
                  diffText={changes?.diffText ?? ''}
                  selectedFile={activeFile}
                  mode={mode}
                  showHeader={false}
                  beforeLabel={
                    changes?.baseRef
                      ? t('beforeHeader', { ref: changes.baseRef })
                      : changes?.baseSha
                        ? t('beforeHeader', { ref: changes.baseSha })
                        : t('beforeHeader', { ref: 'HEAD~1' })
                  }
                  afterLabel={t('afterHeader', {
                    label:
                      effectiveScope === 'turn'
                        ? t('afterTurnSnapshot')
                        : t('afterCurrent'),
                  })}
                />
              )}
            </div>
          </main>
        </div>
      </div>
    </div>
  );
}
