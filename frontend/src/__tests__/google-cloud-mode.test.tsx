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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { ReactNode } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { BotBuilderForm } from '@/components/bots/BotBuilderForm';
import { BotSecretsView } from '@/components/bots/BotSecretsView';
import { QueryProvider } from '@/components/providers/QueryProvider';
import { AuthProvider } from '@/context/AuthContext';
import {
  createBot,
  listModelPrices,
  setAccessToken,
  updateBot,
} from '@/lib/api-client';
import type { AuthSessionResponse, Bot, WorkspaceSummary } from '@/types/api';
import messages from '../../messages/en.json';

// The summary model select lists the same priced models, so model option
// queries are scoped to the bot's own model select.
function modelOptions() {
  return within(screen.getByLabelText(messages.builder.modelLabel));
}

vi.mock('next/navigation', () => ({
  useRouter: () => ({
    push: vi.fn(),
    replace: vi.fn(),
    prefetch: vi.fn(),
    refresh: vi.fn(),
  }),
  usePathname: () => '/bots/bot-1/secrets',
  useParams: () => ({ botId: 'bot-1' }),
}));

vi.mock('@/context/AuthContext', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/context/AuthContext')>();
  return {
    ...actual,
    useAuth: () => ({ user: { id: 'owner-1' } }),
  };
});

vi.mock('@/lib/api-client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api-client')>();
  return {
    ...actual,
    createBot: vi.fn(),
    listModelPrices: vi.fn(),
    updateBot: vi.fn(),
    deleteBot: vi.fn(),
  };
});

const workspace: WorkspaceSummary = {
  id: 'ws-1',
  name: 'Cloud Ops',
  slug: 'cloud-ops',
  defaultDriver: 'docker',
  defaultLocale: 'en',
  role: 'owner',
  createdAt: '2026-12-08T00:00:00Z',
};

const baseBot: Bot = {
  id: 'bot-1',
  workspaceId: 'ws-1',
  ownerUserId: 'owner-1',
  name: 'Vertex',
  description: 'Vertex AI agent',
  avatarSeed: 'vertex',
  llmMode: 'cli',
  llmProvider: 'google-cloud',
  llmModel: 'gemini-3.8-flash',
  googleCloudProject: 'fixture-gcp-project',
  driverType: 'docker',
  replyLanguage: 'en',
  turnTimeoutMinutes: 10,
  status: 'idle',
  mood: 'idle',
  createdAt: '2026-12-08T00:00:00Z',
  updatedAt: '2026-12-08T00:00:00Z',
};

function renderBuilder(children: ReactNode) {
  return render(
    <NextIntlClientProvider locale="en" messages={messages}>
      <QueryClientProvider client={new QueryClient()}>
        {children}
      </QueryClientProvider>
    </NextIntlClientProvider>,
  );
}

function renderSecrets(children: ReactNode) {
  return render(
    <NextIntlClientProvider locale="en" messages={messages}>
      <QueryProvider>
        <AuthProvider>{children}</AuthProvider>
      </QueryProvider>
    </NextIntlClientProvider>,
  );
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

beforeEach(() => {
  vi.mocked(listModelPrices).mockResolvedValue({
    prices: [
      {
        provider: 'openai',
        model: 'gpt-5',
        inputMicrosPerMillion: 0,
        outputMicrosPerMillion: 0,
        cacheMicrosPerMillion: 0,
      },
      {
        provider: 'google',
        model: 'gemini-3.8-flash',
        inputMicrosPerMillion: 300000,
        outputMicrosPerMillion: 2500000,
        cacheMicrosPerMillion: 75000,
      },
    ],
  });
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

describe('google-cloud provider mode UI', () => {
  it('validates project ID, shows Google priced models and pay-per-use notice, and resets on provider switch', async () => {
    vi.mocked(createBot).mockResolvedValue(baseBot);

    renderBuilder(<BotBuilderForm mode="create" workspace={workspace} />);

    fireEvent.change(screen.getByLabelText(messages.builder.nameLabel), {
      target: { value: 'Vertex Helper' },
    });

    const providerSelect = screen.getByLabelText(messages.builder.agentLabel);
    fireEvent.change(providerSelect, { target: { value: 'google-cloud' } });

    const projectInput = screen.getByLabelText(
      messages.builder.googleCloudProjectLabel,
    );
    expect(projectInput).toBeInTheDocument();
    expect(
      screen.getByText(messages.builder.googleCloudBillingNotice),
    ).toBeInTheDocument();

    await waitFor(() =>
      expect(
        modelOptions().getByRole('option', { name: 'gemini-3.8-flash' }),
      ).toBeEnabled(),
    );
    fireEvent.change(screen.getByLabelText(messages.builder.modelLabel), {
      target: { value: 'gemini-3.8-flash' },
    });

    // Empty project ID blocks submission without showing premature warning.
    fireEvent.submit(projectInput.closest('form') as HTMLFormElement);
    expect(createBot).not.toHaveBeenCalled();

    // Non-empty invalid project ID renders validation warning and blocks submission.
    fireEvent.change(projectInput, { target: { value: 'INVALID_PROJ' } });
    expect(
      await screen.findByText(messages.builder.googleCloudProjectInvalid),
    ).toBeInTheDocument();
    fireEvent.submit(projectInput.closest('form') as HTMLFormElement);
    expect(createBot).not.toHaveBeenCalled();

    // Valid project ID submits expected payload.
    fireEvent.change(projectInput, {
      target: { value: 'fixture-gcp-project' },
    });
    fireEvent.submit(projectInput.closest('form') as HTMLFormElement);

    await waitFor(() => {
      expect(createBot).toHaveBeenCalledWith(
        workspace.id,
        expect.objectContaining({
          llmProvider: 'google-cloud',
          llmModel: 'gemini-3.8-flash',
          googleCloudProject: 'fixture-gcp-project',
        }),
      );
    });

    // Switching away removes the field and does not send googleCloudProject.
    vi.mocked(createBot).mockClear();
    fireEvent.change(providerSelect, { target: { value: 'openai' } });
    expect(
      screen.queryByLabelText(messages.builder.googleCloudProjectLabel),
    ).not.toBeInTheDocument();
    await waitFor(() =>
      expect(
        modelOptions().getByRole('option', { name: 'gpt-5' }),
      ).toBeEnabled(),
    );
    fireEvent.change(screen.getByLabelText(messages.builder.modelLabel), {
      target: { value: 'gpt-5' },
    });
    fireEvent.submit(providerSelect.closest('form') as HTMLFormElement);
    await waitFor(() => {
      expect(createBot).toHaveBeenCalledTimes(1);
      const sent = vi.mocked(createBot).mock.calls[0]?.[1];
      expect(sent?.googleCloudProject).toBeUndefined();
    });
  });

  it('loads and updates googleCloudProject in edit mode and stays disabled for viewers', async () => {
    vi.mocked(updateBot).mockResolvedValue({
      ...baseBot,
      googleCloudProject: 'updated-gcp-project',
    });

    renderBuilder(
      <BotBuilderForm mode="edit" workspace={workspace} bot={baseBot} />,
    );

    const projectInput = screen.getByLabelText(
      messages.builder.googleCloudProjectLabel,
    );
    expect(projectInput).toHaveValue('fixture-gcp-project');

    fireEvent.change(projectInput, {
      target: { value: 'updated-gcp-project' },
    });
    fireEvent.submit(projectInput.closest('form') as HTMLFormElement);

    await waitFor(() => {
      expect(updateBot).toHaveBeenCalledWith(
        workspace.id,
        baseBot.id,
        expect.objectContaining({
          googleCloudProject: 'updated-gcp-project',
        }),
      );
    });

    cleanup();
    renderBuilder(
      <BotBuilderForm
        mode="edit"
        workspace={{ ...workspace, role: 'viewer' }}
        bot={baseBot}
      />,
    );
    expect(
      screen.getByLabelText(messages.builder.googleCloudProjectLabel),
    ).toBeDisabled();
  });

  it('configures multiline llm-google-cloud service account secrets in BotSecretsView', async () => {
    setAccessToken('test-token');
    const session: AuthSessionResponse = {
      user: {
        id: 'owner-1',
        email: 'owner@dunkel.tech',
        displayName: 'Owner',
        locale: 'en',
        createdAt: '2026-12-08T00:00:00Z',
      },
      workspaces: [workspace],
      activeWorkspace: workspace,
      accessToken: 'test-token',
    };
    const secretPosts: Array<{ url: string; body: Record<string, unknown> }> =
      [];

    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url =
          typeof input === 'string'
            ? input
            : input instanceof URL
              ? input.toString()
              : input.url;
        const method = (init?.method ?? 'GET').toUpperCase();
        if (url === '/api/auth/refresh') {
          return await Promise.resolve(jsonResponse(session, 200));
        }
        if (
          url === '/api/workspaces/ws-1/bots/bot-1/secrets' &&
          method === 'POST'
        ) {
          const rawBody = typeof init?.body === 'string' ? init.body : '{}';
          const parsed = JSON.parse(rawBody) as Record<string, unknown>;
          secretPosts.push({ url, body: parsed });
          return jsonResponse(
            {
              id: 'sec-gc-1',
              workspaceId: 'ws-1',
              botId: 'bot-1',
              scope: 'bot',
              name: 'llm-google-cloud',
              domainMatch: 'aiplatform.googleapis.com',
              matchSubdomains: false,
              pathPrefix: '',
              authScheme: 'bearer',
              headerName: 'Authorization',
              username: '',
              maskedPreview: 'bot@fixture-gcp-project.iam.gserviceaccount.com',
              usedCount: 0,
              createdAt: '2026-12-08T00:00:00Z',
              updatedAt: '2026-12-08T00:00:00Z',
            },
            201,
          );
        }
        if (
          url === '/api/workspaces/ws-1/bots/bot-1/secrets' ||
          url === '/api/workspaces/ws-1/secrets'
        ) {
          return jsonResponse({ secrets: [] }, 200);
        }
        if (url === '/api/workspaces/ws-1/bots/bot-1/egress') {
          return jsonResponse(
            {
              botId: 'bot-1',
              workspaceId: 'ws-1',
              policy: 'allowlist',
              allowedHosts: [],
              blockedHosts: [],
              effectiveSecretHosts: [],
              revision: 1,
              acknowledgedRevision: 1,
              enforcementStatus: 'applied',
              updatedAt: '2026-12-08T00:00:00Z',
            },
            200,
          );
        }
        if (url.startsWith('/api/workspaces/ws-1/bots/bot-1/egress/logs')) {
          return jsonResponse({ logs: [] }, 200);
        }
        return jsonResponse(
          { error: { code: 'not_found', message: 'not found' } },
          404,
        );
      }),
    );

    renderSecrets(<BotSecretsView workspace={workspace} bot={baseBot} />);

    const tab = await screen.findByRole('tab', {
      name: messages.secrets.cliToolsTabGoogleCloud,
    });
    fireEvent.click(tab);

    const configureBtn = await screen.findByRole('button', {
      name: messages.secrets.googleCloudServiceAccountConfigure,
    });
    fireEvent.click(configureBtn);

    const valueInput = await screen.findByLabelText(
      messages.secrets.valueCreateLabel,
    );
    expect(valueInput.tagName).toBe('TEXTAREA');

    const prettySA = JSON.stringify(
      {
        type: 'service_account',
        project_id: 'fixture-gcp-project',
        private_key_id: 'key-1',
        private_key:
          '-----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----\n',
        client_email: 'bot@fixture-gcp-project.iam.gserviceaccount.com',
        token_uri: 'https://oauth2.googleapis.com/token',
      },
      null,
      2,
    );
    fireEvent.change(valueInput, { target: { value: prettySA } });
    fireEvent.submit(valueInput.closest('form') as HTMLFormElement);

    await waitFor(() => {
      expect(secretPosts).toHaveLength(1);
    });
    expect(secretPosts[0]?.body).toEqual(
      expect.objectContaining({
        name: 'llm-google-cloud',
        domainMatch: 'aiplatform.googleapis.com',
        matchSubdomains: false,
        authScheme: 'bearer',
        value: prettySA,
      }),
    );
  });

  it('opens SecretEditModal with textarea when llm-google-cloud already exists on the bot', async () => {
    setAccessToken('test-token');
    const session: AuthSessionResponse = {
      user: {
        id: 'owner-1',
        email: 'owner@dunkel.tech',
        displayName: 'Owner',
        locale: 'en',
        createdAt: '2026-12-08T00:00:00Z',
      },
      workspaces: [workspace],
      activeWorkspace: workspace,
      accessToken: 'test-token',
    };
    const existingSecret = {
      id: 'sec-gc-1',
      workspaceId: 'ws-1',
      botId: 'bot-1',
      scope: 'bot',
      name: 'llm-google-cloud',
      domainMatch: 'aiplatform.googleapis.com',
      matchSubdomains: false,
      pathPrefix: '',
      authScheme: 'bearer',
      headerName: 'Authorization',
      username: '',
      maskedPreview: 'old@fixture-gcp-project.iam.gserviceaccount.com',
      usedCount: 1,
      lastUsedAt: null,
      createdAt: '2026-12-08T00:00:00Z',
      updatedAt: '2026-12-08T00:00:00Z',
    };
    let currentSecrets = [existingSecret];
    const secretPuts: Array<{ url: string; body: Record<string, unknown> }> =
      [];

    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
        const url =
          typeof input === 'string'
            ? input
            : input instanceof URL
              ? input.toString()
              : input.url;
        const method = (init?.method ?? 'GET').toUpperCase();
        if (url === '/api/auth/refresh') {
          return await Promise.resolve(jsonResponse(session, 200));
        }
        if (
          url === '/api/workspaces/ws-1/bots/bot-1/secrets/sec-gc-1' &&
          method === 'PUT'
        ) {
          const rawBody = typeof init?.body === 'string' ? init.body : '{}';
          const parsed = JSON.parse(rawBody) as Record<string, unknown>;
          secretPuts.push({ url, body: parsed });
          const updated = {
            ...existingSecret,
            maskedPreview:
              'rotated@fixture-gcp-project.iam.gserviceaccount.com',
          };
          currentSecrets = [updated];
          return jsonResponse(updated, 200);
        }
        if (
          url === '/api/workspaces/ws-1/bots/bot-1/secrets' ||
          url === '/api/workspaces/ws-1/secrets'
        ) {
          return jsonResponse({ secrets: currentSecrets }, 200);
        }
        if (url === '/api/workspaces/ws-1/bots/bot-1/egress') {
          return jsonResponse(
            {
              botId: 'bot-1',
              workspaceId: 'ws-1',
              policy: 'allowlist',
              allowedHosts: [],
              blockedHosts: [],
              effectiveSecretHosts: ['aiplatform.googleapis.com'],
              revision: 1,
              acknowledgedRevision: 1,
              enforcementStatus: 'applied',
              updatedAt: '2026-12-08T00:00:00Z',
            },
            200,
          );
        }
        if (url.startsWith('/api/workspaces/ws-1/bots/bot-1/egress/logs')) {
          return jsonResponse({ logs: [] }, 200);
        }
        return jsonResponse(
          { error: { code: 'not_found', message: 'not found' } },
          404,
        );
      }),
    );

    renderSecrets(<BotSecretsView workspace={workspace} bot={baseBot} />);

    const tab = await screen.findByRole('tab', {
      name: messages.secrets.cliToolsTabGoogleCloud,
    });
    fireEvent.click(tab);

    const configureBtn = await screen.findByRole('button', {
      name: messages.secrets.googleCloudServiceAccountConfigure,
    });
    fireEvent.click(configureBtn);

    const dialog = screen.getByRole('dialog');
    const editTextarea = within(dialog).getByLabelText(
      messages.secrets.valueReplaceLabel,
    );
    expect(editTextarea.tagName).toBe('TEXTAREA');

    const rotatedSA = JSON.stringify(
      {
        type: 'service_account',
        project_id: 'fixture-gcp-project',
        private_key_id: 'key-2',
        private_key:
          '-----BEGIN PRIVATE KEY-----\nrotated\n-----END PRIVATE KEY-----\n',
        client_email: 'rotated@fixture-gcp-project.iam.gserviceaccount.com',
        token_uri: 'https://oauth2.googleapis.com/token',
      },
      null,
      2,
    );
    fireEvent.change(editTextarea, { target: { value: rotatedSA } });
    fireEvent.click(
      within(dialog).getByRole('button', {
        name: messages.secrets.updateSubmit,
      }),
    );

    await waitFor(() => {
      expect(secretPuts).toHaveLength(1);
    });
    expect(secretPuts[0]?.body).toEqual(
      expect.objectContaining({
        name: 'llm-google-cloud',
        domainMatch: 'aiplatform.googleapis.com',
        matchSubdomains: false,
        authScheme: 'bearer',
        value: rotatedSA,
      }),
    );
    expect(
      await screen.findByText(
        'rotated@fixture-gcp-project.iam.gserviceaccount.com',
      ),
    ).toBeInTheDocument();
  });
});
