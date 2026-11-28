// SPDX-License-Identifier: AGPL-3.0-only

import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { SandboxAccessPanel } from '@/components/settings/SandboxAccessPanel';
import { ApprovalCard } from '@/components/team/ApprovalCard';
import { canDecideApproval } from '@/components/team/approvals';
import { ApiClientError, requestJson } from '@/lib/api-client';
import type { Bot } from '@/types/api';
import type { components } from '@/types/openapi.gen';
import messages from '../../messages/en.json';

vi.mock('@/lib/api-client', async () => {
  const actual =
    await vi.importActual<typeof import('@/lib/api-client')>(
      '@/lib/api-client',
    );
  return { ...actual, requestJson: vi.fn(), getAccessToken: vi.fn(() => null) };
});

const request = vi.mocked(requestJson);
type SandboxHTTPGrant = components['schemas']['SandboxHTTPGrant'];
type Approval = components['schemas']['Approval'];

const bots: Bot[] = [
  {
    id: 'bot-a',
    workspaceId: 'ws-1',
    name: 'Atlas',
    description: 'QA bot',
    avatarSeed: 'atlas-001',
    llmMode: 'cli',
    llmProvider: 'claude',
    llmModel: 'sonnet',
    driverType: 'docker',
    replyLanguage: 'en',
    turnTimeoutMinutes: 10,
    status: 'action',
    mood: 'action',
    createdAt: '2026-11-28T00:00:00Z',
    updatedAt: '2026-11-28T00:00:00Z',
  },
  {
    id: 'bot-b',
    workspaceId: 'ws-1',
    name: 'Ferrit',
    description: 'Frontend builder',
    avatarSeed: 'ferrit-002',
    llmMode: 'cli',
    llmProvider: 'claude',
    llmModel: 'sonnet',
    driverType: 'docker',
    replyLanguage: 'en',
    turnTimeoutMinutes: 10,
    status: 'action',
    mood: 'action',
    createdAt: '2026-11-28T00:00:00Z',
    updatedAt: '2026-11-28T00:00:00Z',
  },
];

const existingGrant: SandboxHTTPGrant = {
  id: 'grant-1',
  workspaceId: 'ws-1',
  sourceBotId: 'bot-a',
  sourceBotName: 'Atlas',
  sourceBotAvatarSeed: 'atlas-001',
  destinationBotId: 'bot-b',
  destinationBotName: 'Ferrit',
  destinationBotAvatarSeed: 'ferrit-002',
  destinationStatus: 'running',
  destinationPort: 8080,
  protocol: 'http',
  internalUrl: 'http://bot-b.sandbox.botbox.internal:8080',
  createdByName: 'Jan',
  createdAt: '2026-11-28T10:00:00Z',
};

function renderWithIntl(ui: React.ReactElement) {
  return render(
    <NextIntlClientProvider locale="en" messages={messages}>
      {ui}
    </NextIntlClientProvider>,
  );
}

describe('SandboxAccessPanel and in-chat sandbox_http ApprovalCard', () => {
  const writeClipboard = vi.fn().mockResolvedValue(undefined);

  beforeEach(() => {
    request.mockReset();
    writeClipboard.mockClear();
    Object.assign(navigator, {
      clipboard: { writeText: writeClipboard },
    });
  });

  afterEach(() => {
    cleanup();
  });

  it('blocks member and viewer mutations without fetching sandbox-grants', () => {
    renderWithIntl(<SandboxAccessPanel workspaceId="ws-1" role="member" />);
    expect(
      screen.getByText('Administrator access required'),
    ).toBeInTheDocument();
    expect(request).not.toHaveBeenCalled();
  });

  it('lists, validates, creates, copies, and revokes grants for owners', async () => {
    request.mockImplementation((url, opts) => {
      if (url.endsWith('/sandbox-grants') && !opts?.method) {
        return Promise.resolve({ grants: [existingGrant] });
      }
      if (url.endsWith('/bots')) {
        return Promise.resolve({ bots });
      }
      if (url.endsWith('/sandbox-grants') && opts?.method === 'POST') {
        return Promise.resolve({
          ...existingGrant,
          id: 'grant-2',
          destinationPort: 3000,
          internalUrl: 'http://bot-b.sandbox.botbox.internal:3000',
        });
      }
      if (
        url.endsWith('/sandbox-grants/grant-1') &&
        opts?.method === 'DELETE'
      ) {
        return Promise.resolve(undefined);
      }
      return Promise.reject(new Error(`Unexpected call: ${url}`));
    });

    renderWithIntl(<SandboxAccessPanel workspaceId="ws-1" role="owner" />);

    await waitFor(() => {
      const table = screen.getByRole('table');
      expect(
        within(table).getByText('http://bot-b.sandbox.botbox.internal:8080'),
      ).toBeInTheDocument();
    });

    // Copy internal URL
    fireEvent.click(screen.getByRole('button', { name: 'Copy' }));
    await waitFor(() => {
      expect(writeClipboard).toHaveBeenCalledWith(
        'http://bot-b.sandbox.botbox.internal:8080',
      );
    });

    // Reserved ports rejected client-side before POST
    const portInput = screen.getByLabelText('Destination port');
    fireEvent.change(portInput, { target: { value: '9090' } });
    fireEvent.click(screen.getByRole('button', { name: /Create grant/ }));
    expect(
      screen.getByText(/Port 9090 is reserved for platform services/),
    ).toBeInTheDocument();

    fireEvent.change(portInput, { target: { value: '9222' } });
    fireEvent.click(screen.getByRole('button', { name: /Create grant/ }));
    expect(
      screen.getByText(/Port 9222 is reserved for platform services/),
    ).toBeInTheDocument();

    // Valid port creates grant
    fireEvent.change(portInput, { target: { value: '3000' } });
    fireEvent.click(screen.getByRole('button', { name: /Create grant/ }));
    await waitFor(() => {
      const table = screen.getByRole('table');
      expect(
        within(table).getByText('http://bot-b.sandbox.botbox.internal:3000'),
      ).toBeInTheDocument();
    });

    // Revoke existing grant
    const [, revokeButton] = screen.getAllByRole('button', { name: 'Revoke' });
    if (!revokeButton) {
      throw new Error('Expected second revoke button');
    }
    fireEvent.click(revokeButton);
    await waitFor(() => {
      expect(
        screen.getByText(/Sandbox HTTP grant revoked/),
      ).toBeInTheDocument();
    });
  });

  it('surfaces duplicate conflict errors safely via next-intl', async () => {
    request.mockImplementation((url, opts) => {
      if (url.endsWith('/sandbox-grants') && !opts?.method) {
        return Promise.resolve({ grants: [existingGrant] });
      }
      if (url.endsWith('/bots')) {
        return Promise.resolve({ bots });
      }
      if (url.endsWith('/sandbox-grants') && opts?.method === 'POST') {
        return Promise.reject(
          new ApiClientError(409, 'sandbox_grant.duplicate', 'duplicate'),
        );
      }
      return Promise.reject(new Error(`Unexpected call: ${url}`));
    });

    renderWithIntl(<SandboxAccessPanel workspaceId="ws-1" role="admin" />);
    await waitFor(() => {
      expect(
        screen.getByRole('button', { name: /Create grant/ }),
      ).toBeEnabled();
    });
    fireEvent.click(screen.getByRole('button', { name: /Create grant/ }));
    await waitFor(() => {
      expect(
        screen.getByText(/An identical sandbox HTTP grant already exists/),
      ).toBeInTheDocument();
    });
  });

  it('enforces Owner/Admin RBAC on in-chat sandbox_http approval cards', () => {
    const pending: Approval = {
      id: 'app-1',
      botId: 'bot-a',
      conversationId: 'group-1',
      kind: 'sandbox_http',
      status: 'pending',
      sourceBotId: 'bot-a',
      destinationBotId: 'bot-b',
      destinationBotName: 'Ferrit',
      destinationPort: 8080,
      protocol: 'http',
      internalUrl: 'http://bot-b.sandbox.botbox.internal:8080',
      reason: 'Run Playwright accessibility checks',
      createdAt: '2026-11-28T14:13:00Z',
    };

    expect(canDecideApproval('owner', pending)).toBe(true);
    expect(canDecideApproval('admin', pending)).toBe(true);
    expect(canDecideApproval('member', pending)).toBe(false);
    expect(canDecideApproval('viewer', pending)).toBe(false);

    const onDecide = vi.fn();
    renderWithIntl(
      <ApprovalCard
        approval={pending}
        botName="Atlas"
        where="#frontend-preview"
        avatarSeed="atlas-001"
        canDecide={canDecideApproval('owner', pending)}
        canManageSandbox
        onDecide={onDecide}
      />,
    );

    expect(
      screen.getByText("Allow HTTP access to Ferrit's computer"),
    ).toBeInTheDocument();
    expect(
      screen.getByText('http://bot-b.sandbox.botbox.internal:8080'),
    ).toBeInTheDocument();
    expect(
      screen.getByText('Run Playwright accessibility checks'),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Deny' }));
    expect(onDecide).toHaveBeenCalledWith('denied');

    fireEvent.click(screen.getByRole('button', { name: /Allow HTTP access/ }));
    expect(onDecide).toHaveBeenCalledWith('approved');

    cleanup();
    const approved: Approval = { ...pending, status: 'approved' };
    renderWithIntl(
      <ApprovalCard
        approval={approved}
        botName="Atlas"
        where="#frontend-preview"
        avatarSeed="atlas-001"
        canDecide={false}
        canManageSandbox
      />,
    );
    expect(screen.getByText('Approved')).toBeInTheDocument();
    expect(
      screen.getByRole('link', { name: /Manage in Sandbox access/ }),
    ).toHaveAttribute('href', '/settings/sandbox-access');
  });
});
