// SPDX-License-Identifier: AGPL-3.0-only

import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import type { ReactElement } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { GitChangeCard } from '@/components/git/GitChangeCard';
import { GitChangesPanel } from '@/components/git/GitChangesPanel';
import { GitDiffOverlayModal } from '@/components/git/GitDiffOverlayModal';
import {
  ApiClientError,
  getBotGitChanges,
  listBotGitRepos,
} from '@/lib/api-client';
import type { components } from '@/types/openapi.gen';
import messages from '../../../../messages/en.json';

vi.mock('@/lib/api-client', async () => {
  const actual =
    await vi.importActual<typeof import('@/lib/api-client')>(
      '@/lib/api-client',
    );
  return {
    ...actual,
    listBotGitRepos: vi.fn(),
    getBotGitChanges: vi.fn(),
  };
});

const SAMPLE_DIFF = [
  'diff --git a/models/fetchmail.py b/models/fetchmail.py',
  '--- a/models/fetchmail.py',
  '+++ b/models/fetchmail.py',
  '@@ -12,2 +12,3 @@ def _fetch_mail(self):',
  '-    return server.fetch()',
  '+    self.retry_count += 1',
  '+    return server.fetch_with_backoff()',
  'diff --git a/tests/test_imap.py b/tests/test_imap.py',
  '--- /dev/null',
  '+++ b/tests/test_imap.py',
  '@@ -0,0 +1,2 @@',
  '+def test_retry():',
  '+    assert True',
].join('\n');

const SAMPLE_CARD: components['schemas']['ChatMessageGitChanges'] = {
  snapshotId: 'snap-1',
  turnId: 'turn-1',
  botId: 'bot-1',
  repoPath: '/home/bot/dt_cron',
  repoName: 'dt_cron',
  branch: 'fix/imap-retry',
  headSha: 'a84f2c1',
  filesChanged: 2,
  additions: 4,
  deletions: 1,
  truncated: false,
  files: [
    {
      path: 'models/fetchmail.py',
      status: 'modified',
      additions: 2,
      deletions: 1,
      binary: false,
      truncated: false,
    },
    {
      path: 'tests/test_imap.py',
      status: 'added',
      additions: 2,
      deletions: 0,
      binary: false,
      truncated: false,
    },
  ],
};

function renderWithProviders(ui: ReactElement) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return render(
    <QueryClientProvider client={client}>
      <NextIntlClientProvider locale="en" messages={messages}>
        {ui}
      </NextIntlClientProvider>
    </QueryClientProvider>,
  );
}

describe('Git diff UI components', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(listBotGitRepos).mockResolvedValue({
      repos: [
        {
          path: '/home/bot/dt_cron',
          name: 'dt_cron',
          branch: 'fix/imap-retry',
          headSha: 'a84f2c1',
          dirtyFiles: 2,
          untrackedFiles: 1,
          branches: ['fix/imap-retry', 'main', 'odoo-20', 'origin/odoo-20'],
        },
        {
          path: '/home/bot/docs',
          name: 'docs',
          branch: 'main',
          headSha: '1122334',
          dirtyFiles: 0,
          untrackedFiles: 0,
          branches: ['main', 'master'],
        },
      ],
    });
    vi.mocked(getBotGitChanges).mockImplementation((_ws, _bot, opts) =>
      Promise.resolve({
        botId: 'bot-1',
        scope: opts.scope,
        snapshotId: opts.snapshotId,
        repoPath: opts.repo ?? '/home/bot/dt_cron',
        repoName: opts.repo === '/home/bot/docs' ? 'docs' : 'dt_cron',
        branch: 'fix/imap-retry',
        headSha: 'a84f2c1',
        baseRef: opts.scope === 'branch' ? (opts.baseRef ?? 'main') : undefined,
        baseSha: opts.scope === 'branch' ? '0011223' : undefined,
        availableBaseRefs:
          opts.scope === 'branch'
            ? opts.repo === '/home/bot/docs'
              ? ['main', 'master']
              : ['fix/imap-retry', 'main', 'odoo-20', 'origin/odoo-20']
            : undefined,
        filesChanged: 2,
        additions: 4,
        deletions: 1,
        files: SAMPLE_CARD.files,
        untrackedFiles: ['tmp_debug.log'],
        diffText: SAMPLE_DIFF,
        truncated: false,
        sandboxRunning: true,
        capturedAt: '2026-12-07T14:21:00Z',
      }),
    );
  });

  afterEach(() => {
    cleanup();
  });

  it('renders GitChangeCard with amber deletions (zero red) and triggers inspection', () => {
    const onInspect = vi.fn();
    const { container } = renderWithProviders(
      <GitChangeCard
        changes={SAMPLE_CARD}
        botName="Atlas"
        onInspect={onInspect}
      />,
    );

    expect(screen.getByText('Atlas · dt_cron')).toBeInTheDocument();
    expect(screen.getByText('fix/imap-retry')).toBeInTheDocument();
    expect(screen.getByText('+4')).toBeInTheDocument();
    const delBadges = screen.getAllByText('−1');
    expect(delBadges.length).toBeGreaterThan(0);
    for (const badge of delBadges) {
      expect(badge).toHaveClass('text-amber');
    }
    expect(container.innerHTML).not.toMatch(/text-red-|bg-red-|border-red-/);

    fireEvent.click(
      screen.getByRole('button', {
        name: 'Modified models/fetchmail.py +2 −1',
      }),
    );
    expect(onInspect).toHaveBeenCalledWith(SAMPLE_CARD, 'models/fetchmail.py');

    fireEvent.click(screen.getByRole('button', { name: 'View diff' }));
    expect(onInspect).toHaveBeenCalledWith(SAMPLE_CARD, 'models/fetchmail.py');
  });

  it('switches scopes, layout modes, and repositories in GitChangesPanel', async () => {
    const onExpandDiff = vi.fn();
    renderWithProviders(
      <GitChangesPanel
        workspaceId="ws-1"
        botId="bot-1"
        botName="Atlas"
        botAvatarSeed="atlas-005a"
        sandboxRunning
        variant="workspace"
        selection={{
          botId: 'bot-1',
          snapshotId: 'snap-1',
          repoPath: '/home/bot/dt_cron',
          filePath: 'models/fetchmail.py',
          scope: 'turn',
        }}
        onExpandDiff={onExpandDiff}
      />,
    );

    await waitFor(() => {
      expect(getBotGitChanges).toHaveBeenCalledWith('ws-1', 'bot-1', {
        scope: 'turn',
        snapshotId: 'snap-1',
        repo: undefined,
      });
    });
    expect(
      await screen.findByText('return server.fetch_with_backoff()'),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Split' }));
    expect(screen.getByText('Before · HEAD')).toBeInTheDocument();
    expect(screen.getByText('After · Turn snapshot')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Working tree' }));
    await waitFor(() => {
      expect(getBotGitChanges).toHaveBeenCalledWith('ws-1', 'bot-1', {
        scope: 'working_tree',
        snapshotId: undefined,
        repo: '/home/bot/dt_cron',
      });
    });

    fireEvent.change(screen.getByRole('combobox', { name: 'Repository' }), {
      target: { value: '/home/bot/docs' },
    });
    await waitFor(() => {
      expect(getBotGitChanges).toHaveBeenCalledWith('ws-1', 'bot-1', {
        scope: 'working_tree',
        snapshotId: undefined,
        repo: '/home/bot/docs',
      });
    });

    fireEvent.click(screen.getByRole('button', { name: 'Expand diff' }));
    expect(onExpandDiff).toHaveBeenCalledTimes(1);
  });

  it('keeps turn snapshot readable when sandbox is stopped and shows error on failure', async () => {
    renderWithProviders(
      <GitChangesPanel
        workspaceId="ws-1"
        botId="bot-1"
        botName="Atlas"
        botAvatarSeed="atlas-005a"
        sandboxRunning={false}
        variant="workspace"
        selection={{
          botId: 'bot-1',
          snapshotId: 'snap-1',
          scope: 'turn',
        }}
      />,
    );

    await waitFor(() => {
      expect(
        screen.getByText(
          'Sandbox is stopped — showing persisted turn snapshot.',
        ),
      ).toBeInTheDocument();
    });
    expect(
      await screen.findByText('return server.fetch_with_backoff()'),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Working tree' }));
    expect(
      screen.getByText(
        'Start the bot sandbox to inspect live working-tree or branch diffs.',
      ),
    ).toBeInTheDocument();

    cleanup();
    vi.mocked(getBotGitChanges).mockRejectedValue(
      new ApiClientError(502, 'sandbox_unavailable', 'failed'),
    );
    renderWithProviders(
      <GitChangesPanel
        workspaceId="ws-1"
        botId="bot-1"
        botName="Atlas"
        botAvatarSeed="atlas-005a"
        sandboxRunning
        variant="workspace"
      />,
    );

    await waitFor(() => {
      expect(
        screen.getByText('Could not load Git changes from the bot sandbox.'),
      ).toBeInTheDocument();
    });
  });

  it('filters files, hides ask button for viewers, and closes on Escape in GitDiffOverlayModal', async () => {
    const onClose = vi.fn();
    const onOpenInFiles = vi.fn();
    const onAskBot = vi.fn();

    const { rerender } = renderWithProviders(
      <GitDiffOverlayModal
        open
        workspaceId="ws-1"
        botId="bot-1"
        botName="Atlas"
        botAvatarSeed="atlas-005a"
        sandboxRunning
        canPost
        initialScope="working_tree"
        initialMode="split"
        onClose={onClose}
        onOpenInFiles={onOpenInFiles}
        onAskBotAboutFile={onAskBot}
      />,
    );

    await waitFor(() => {
      expect(screen.getByRole('dialog')).toBeInTheDocument();
    });
    expect(await screen.findByText('tmp_debug.log')).toBeInTheDocument();
    expect(
      screen.getByText('Read from sandbox git · secret values redacted'),
    ).toBeInTheDocument();

    fireEvent.change(
      screen.getByRole('textbox', { name: 'Filter changed files' }),
      { target: { value: 'test_imap' } },
    );
    expect(screen.queryByText('fetchmail.py')).not.toBeInTheDocument();
    expect(screen.getByText('test_imap.py')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Open in Files' }));
    expect(onOpenInFiles).toHaveBeenCalledWith(
      '/home/bot/dt_cron',
      'tests/test_imap.py',
    );

    fireEvent.click(
      screen.getByRole('button', { name: 'Ask Atlas about file' }),
    );
    expect(onAskBot).toHaveBeenCalledWith('dt_cron', 'tests/test_imap.py');

    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);

    // Viewer mode (canPost=false) must not expose Ask button.
    rerender(
      <QueryClientProvider
        client={
          new QueryClient({ defaultOptions: { queries: { retry: false } } })
        }
      >
        <NextIntlClientProvider locale="en" messages={messages}>
          <GitDiffOverlayModal
            open
            workspaceId="ws-1"
            botId="bot-1"
            botName="Atlas"
            botAvatarSeed="atlas-005a"
            sandboxRunning
            canPost={false}
            initialScope="working_tree"
            initialMode="split"
            onClose={onClose}
          />
        </NextIntlClientProvider>
      </QueryClientProvider>,
    );
    expect(
      screen.queryByRole('button', { name: 'Ask Atlas about file' }),
    ).not.toBeInTheDocument();
  });

  it('allows selecting a custom base branch (e.g. odoo-20), resets on repo switch, and toggles fullscreen in GitDiffOverlayModal', async () => {
    const onExpandDiff = vi.fn();
    renderWithProviders(
      <GitChangesPanel
        workspaceId="ws-1"
        botId="bot-1"
        botName="Atlas"
        botAvatarSeed="atlas-005a"
        sandboxRunning
        variant="workspace"
        onExpandDiff={onExpandDiff}
      />,
    );

    fireEvent.click(screen.getByRole('button', { name: 'Branch vs main' }));
    const baseBranchSelect = await screen.findByRole('combobox', {
      name: 'Base branch',
    });
    expect(baseBranchSelect).toBeInTheDocument();

    fireEvent.change(baseBranchSelect, { target: { value: 'odoo-20' } });
    await waitFor(() => {
      expect(getBotGitChanges).toHaveBeenCalledWith('ws-1', 'bot-1', {
        scope: 'branch',
        snapshotId: undefined,
        repo: '/home/bot/dt_cron',
        baseRef: 'odoo-20',
      });
    });

    fireEvent.click(screen.getByRole('button', { name: 'Expand diff' }));
    expect(onExpandDiff).toHaveBeenCalledWith(
      expect.objectContaining({
        scope: 'branch',
        repoPath: '/home/bot/dt_cron',
        baseRef: 'odoo-20',
      }),
    );

    // Switching repo resets selected baseRef so a branch from repo A is not sent for repo B.
    fireEvent.change(screen.getByRole('combobox', { name: 'Repository' }), {
      target: { value: '/home/bot/docs' },
    });
    await waitFor(() => {
      expect(getBotGitChanges).toHaveBeenCalledWith('ws-1', 'bot-1', {
        scope: 'branch',
        snapshotId: undefined,
        repo: '/home/bot/docs',
      });
    });

    cleanup();
    const onClose = vi.fn();
    renderWithProviders(
      <GitDiffOverlayModal
        open
        workspaceId="ws-1"
        botId="bot-1"
        botName="Atlas"
        botAvatarSeed="atlas-005a"
        sandboxRunning
        initialScope="branch"
        initialRepoPath="/home/bot/dt_cron"
        initialBaseRef="odoo-20"
        onClose={onClose}
      />,
    );

    const modalBaseSelect = await screen.findByRole('combobox', {
      name: 'Base branch',
    });
    expect(modalBaseSelect).toHaveValue('odoo-20');
    await screen.findByRole('option', { name: 'vs origin/odoo-20' });
    fireEvent.change(modalBaseSelect, { target: { value: 'origin/odoo-20' } });
    await waitFor(() => {
      expect(getBotGitChanges).toHaveBeenCalledWith('ws-1', 'bot-1', {
        scope: 'branch',
        snapshotId: undefined,
        repo: '/home/bot/dt_cron',
        baseRef: 'origin/odoo-20',
      });
    });

    const dialog = screen.getByRole('dialog');
    const fsBtn = screen.getByRole('button', { name: 'Fullscreen' });
    expect(fsBtn).toHaveAttribute('aria-pressed', 'false');

    fireEvent.click(fsBtn);
    const exitFsBtn = screen.getByRole('button', { name: 'Exit fullscreen' });
    expect(exitFsBtn).toHaveAttribute('aria-pressed', 'true');
    expect(dialog).toHaveClass('h-[100dvh]', 'w-screen');

    // First Escape exits fullscreen without closing the modal.
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).not.toHaveBeenCalled();
    expect(screen.getByRole('button', { name: 'Fullscreen' })).toHaveAttribute(
      'aria-pressed',
      'false',
    );

    // Second Escape closes the modal.
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);
  });
});
