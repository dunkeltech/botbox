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
import { LLMEndpointsPanel } from '@/components/settings/LLMEndpointsPanel';
import {
  ApiClientError,
  createBot,
  createLLMEndpoint,
  listLLMEndpointModels,
  listLLMEndpoints,
  listModelPrices,
  updateBot,
  updateLLMEndpoint,
} from '@/lib/api-client';
import type { Bot, LLMEndpoint, WorkspaceSummary } from '@/types/api';
import messages from '../../messages/en.json';

vi.mock('next/navigation', () => ({
  useRouter: () => ({
    push: vi.fn(),
    replace: vi.fn(),
    prefetch: vi.fn(),
    refresh: vi.fn(),
  }),
  usePathname: () => '/bots/new',
  useParams: () => ({}),
}));

vi.mock('@/context/AuthContext', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/context/AuthContext')>();
  return { ...actual, useAuth: () => ({ user: { id: 'owner-1' } }) };
});

vi.mock('@/lib/api-client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api-client')>();
  return {
    ...actual,
    createBot: vi.fn(),
    updateBot: vi.fn(),
    deleteBot: vi.fn(),
    listModelPrices: vi.fn(),
    listLLMEndpoints: vi.fn(),
    listLLMEndpointModels: vi.fn(),
    createLLMEndpoint: vi.fn(),
    updateLLMEndpoint: vi.fn(),
    deleteLLMEndpoint: vi.fn(),
  };
});

const workspace: WorkspaceSummary = {
  id: 'ws-1',
  name: 'Company',
  slug: 'company',
  defaultDriver: 'docker',
  defaultLocale: 'en',
  role: 'owner',
  createdAt: '2026-12-11T00:00:00Z',
};

const gateway: LLMEndpoint = {
  id: 'gw-1',
  workspaceId: 'ws-1',
  name: 'Company gateway',
  baseUrl: 'https://gateway.example.com/v1',
  anthropicBaseUrl: 'https://gateway.example.com/v1',
  openaiResponses: false,
  authHeader: 'authorization',
  anthropicSubscriptionHeader: 'x-gateway-key',
  hasApiKey: true,
  tokenStatus: 'expired',
  tokenExpiresAt: '2026-12-11T07:00:00Z',
  botCount: 1,
  createdAt: '2026-12-11T00:00:00Z',
  updatedAt: '2026-12-11T00:00:00Z',
};

const modelServer: LLMEndpoint = {
  ...gateway,
  id: 'ep-2',
  name: 'LM Studio',
  baseUrl: 'http://localhost:1234/v1',
  anthropicBaseUrl: undefined,
  authHeader: 'authorization',
  hasApiKey: false,
  tokenStatus: 'none',
  tokenExpiresAt: undefined,
  anthropicSubscriptionHeader: undefined,
  botCount: 0,
};

const claudeBot: Bot = {
  id: 'bot-1',
  workspaceId: 'ws-1',
  ownerUserId: 'owner-1',
  name: 'Claude',
  description: '',
  avatarSeed: 'claude',
  llmMode: 'cli',
  llmProvider: 'anthropic',
  llmModel: 'anthropic/claude-opus-5-5',
  llmEndpointId: 'gw-1',
  driverType: 'docker',
  replyLanguage: 'en',
  turnTimeoutMinutes: 10,
  status: 'idle',
  mood: 'idle',
  createdAt: '2026-12-11T00:00:00Z',
  updatedAt: '2026-12-11T00:00:00Z',
};

function renderWithProviders(children: ReactNode) {
  return render(
    <NextIntlClientProvider locale="en" messages={messages}>
      <QueryClientProvider
        client={
          new QueryClient({ defaultOptions: { queries: { retry: false } } })
        }
      >
        {children}
      </QueryClientProvider>
    </NextIntlClientProvider>,
  );
}

const zeroPrice = {
  inputMicrosPerMillion: 0,
  outputMicrosPerMillion: 0,
  cacheMicrosPerMillion: 0,
};

beforeEach(() => {
  vi.mocked(listModelPrices).mockResolvedValue({
    prices: [
      {
        provider: 'anthropic',
        model: 'anthropic/claude-opus-5-5',
        ...zeroPrice,
      },
      { provider: 'anthropic', model: 'claude-opus-5-5', ...zeroPrice },
    ],
  });
  vi.mocked(listLLMEndpoints).mockResolvedValue({
    endpoints: [gateway, modelServer],
  });
  vi.mocked(listLLMEndpointModels).mockResolvedValue({
    models: ['anthropic/claude-opus-5-5', 'anthropic/claude-mythos-5-2'],
  });
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe('AI gateway settings', () => {
  it('shows protocols and token status in text, never by colour alone', async () => {
    renderWithProviders(<LLMEndpointsPanel workspaceId="ws-1" role="admin" />);
    expect(await screen.findByText('Company gateway')).toBeInTheDocument();
    expect(
      screen.getByText(messages.llmEndpoints.tokenExpired),
    ).toBeInTheDocument();
    expect(
      screen.getByText(/Serves: OpenAI Chat · Anthropic/),
    ).toBeInTheDocument();
    // A bearer token needs no header note; subscriptions name their header.
    expect(screen.queryByText(/Token in/)).toBeNull();
    expect(
      screen.getByText(
        /Claude subscriptions allowed \(token in x-gateway-key\)/,
      ),
    ).toBeInTheDocument();
  });

  it('creates a gateway with its protocols, header and expiry', async () => {
    vi.mocked(listLLMEndpoints).mockResolvedValue({ endpoints: [] });
    vi.mocked(createLLMEndpoint).mockResolvedValue(gateway);
    renderWithProviders(<LLMEndpointsPanel workspaceId="ws-1" role="owner" />);
    const form = await screen.findByRole('form', {
      name: messages.llmEndpoints.addTitle,
    });
    const field = (label: string) => within(form).getByLabelText(label);
    fireEvent.change(field(messages.llmEndpoints.name), {
      target: { value: 'Company gateway' },
    });
    fireEvent.change(field(messages.llmEndpoints.baseUrl), {
      target: { value: 'https://gateway.example.com/v1' },
    });
    fireEvent.change(field(messages.llmEndpoints.apiKey), {
      target: { value: 'gw-secret' },
    });
    fireEvent.change(field(messages.llmEndpoints.authHeader), {
      target: { value: 'x-gateway-key' },
    });
    fireEvent.change(field(messages.llmEndpoints.anthropicBaseUrl), {
      target: { value: 'https://gateway.example.com/v1' },
    });
    fireEvent.change(field(messages.llmEndpoints.tokenExpiresAt), {
      target: { value: '2026-12-11T19:00' },
    });
    fireEvent.click(field(messages.llmEndpoints.openaiResponses));
    fireEvent.submit(form);
    await waitFor(() => expect(createLLMEndpoint).toHaveBeenCalled());
    const [, body] = vi.mocked(createLLMEndpoint).mock.calls[0]!;
    expect(body).toMatchObject({
      name: 'Company gateway',
      baseUrl: 'https://gateway.example.com/v1',
      apiKey: 'gw-secret',
      authHeader: 'x-gateway-key',
      anthropicBaseUrl: 'https://gateway.example.com/v1',
      openaiResponses: true,
      tokenExpiresAt: new Date('2026-12-11T19:00').toISOString(),
    });
    expect(body).not.toHaveProperty('geminiBaseUrl');
    expect(body).not.toHaveProperty('anthropicSubscriptionHeader');
    expect(screen.queryByText('gw-secret')).toBeNull();
  });

  it('warns when a subscription would put the gateway token in Authorization', async () => {
    vi.mocked(listLLMEndpoints).mockResolvedValue({ endpoints: [] });
    renderWithProviders(<LLMEndpointsPanel workspaceId="ws-1" role="owner" />);
    const form = await screen.findByRole('form', {
      name: messages.llmEndpoints.addTitle,
    });
    const header = within(form).getByLabelText(
      messages.llmEndpoints.anthropicSubscriptionHeader,
    );
    fireEvent.change(
      within(form).getByLabelText(messages.llmEndpoints.anthropicBaseUrl),
      { target: { value: 'https://gateway.example.com/v1' } },
    );
    fireEvent.change(header, { target: { value: 'Authorization' } });
    expect(
      within(form).getByText(
        messages.llmEndpoints.anthropicSubscriptionNeedsHeader,
      ),
    ).toBeInTheDocument();
    fireEvent.change(header, { target: { value: 'x-gateway-key' } });
    expect(
      within(form).queryByText(
        messages.llmEndpoints.anthropicSubscriptionNeedsHeader,
      ),
    ).toBeNull();
  });

  it('replaces a token without resending the old expiry', async () => {
    vi.mocked(updateLLMEndpoint).mockResolvedValue({
      ...gateway,
      tokenStatus: 'unknown',
      tokenExpiresAt: undefined,
    });
    renderWithProviders(<LLMEndpointsPanel workspaceId="ws-1" role="owner" />);
    fireEvent.click(
      await screen.findByRole('button', { name: 'Edit Company gateway' }),
    );
    const form = screen.getByRole('form', { name: 'Edit Company gateway' });
    fireEvent.change(
      within(form).getByLabelText(messages.llmEndpoints.replaceKey),
      { target: { value: 'gw-new-secret' } },
    );
    fireEvent.submit(form);
    await waitFor(() => expect(updateLLMEndpoint).toHaveBeenCalled());
    const [, , body] = vi.mocked(updateLLMEndpoint).mock.calls[0]!;
    expect(body).toMatchObject({
      apiKey: 'gw-new-secret',
      authHeader: 'authorization',
      anthropicSubscriptionHeader: 'x-gateway-key',
    });
    expect(body).not.toHaveProperty('tokenExpiresAt');
    expect(body).not.toHaveProperty('clearTokenExpiresAt');
  });

  it('hides management controls from members', async () => {
    renderWithProviders(<LLMEndpointsPanel workspaceId="ws-1" role="member" />);
    expect(await screen.findByText('Company gateway')).toBeInTheDocument();
    expect(
      screen.queryByRole('form', { name: messages.llmEndpoints.addTitle }),
    ).toBeNull();
    expect(
      screen.queryByRole('button', { name: 'Edit Company gateway' }),
    ).toBeNull();
  });
});

describe('AI gateway in the bot builder', () => {
  it('offers only gateways that serve the agent protocol and sends the binding', async () => {
    vi.mocked(createBot).mockResolvedValue(claudeBot);
    renderWithProviders(<BotBuilderForm mode="create" workspace={workspace} />);
    fireEvent.change(screen.getByLabelText(messages.builder.nameLabel), {
      target: { value: 'Claude' },
    });
    const gatewaySelect = await screen.findByLabelText(
      messages.builder.gatewayLabel,
    );
    const options = within(gatewaySelect)
      .getAllByRole('option')
      .map((option) => option.textContent);
    // LM Studio serves only Chat Completions, so Claude Code cannot use it.
    expect(options).toEqual([
      messages.builder.gatewayDirect,
      'Company gateway',
    ]);
    fireEvent.change(gatewaySelect, { target: { value: 'gw-1' } });
    const modelSelect = screen.getByLabelText(messages.builder.modelLabel);
    await waitFor(() =>
      expect(
        within(modelSelect).getByRole('option', {
          name: 'anthropic/claude-opus-5-5',
        }),
      ).toBeEnabled(),
    );
    expect(listLLMEndpointModels).toHaveBeenCalledWith('ws-1', 'gw-1');
    // The gateway's own list shows models that still need a price.
    expect(
      await within(modelSelect).findByRole('option', {
        name: 'anthropic/claude-mythos-5-2 (no price)',
      }),
    ).toBeDisabled();
    fireEvent.change(modelSelect, {
      target: { value: 'anthropic/claude-opus-5-5' },
    });
    fireEvent.submit(gatewaySelect.closest('form') as HTMLFormElement);
    await waitFor(() => expect(createBot).toHaveBeenCalled());
    expect(vi.mocked(createBot).mock.calls[0]![1]).toMatchObject({
      llmProvider: 'anthropic',
      llmModel: 'anthropic/claude-opus-5-5',
      llmEndpointId: 'gw-1',
    });
  });

  it('hides the gateway choice when no gateway serves the agent', async () => {
    vi.mocked(listLLMEndpoints).mockResolvedValue({ endpoints: [modelServer] });
    renderWithProviders(<BotBuilderForm mode="create" workspace={workspace} />);
    await waitFor(() => expect(listLLMEndpoints).toHaveBeenCalled());
    expect(screen.queryByLabelText(messages.builder.gatewayLabel)).toBeNull();
  });

  it('drops a saved gateway with clearLlmEndpoint', async () => {
    vi.mocked(updateBot).mockResolvedValue({
      ...claudeBot,
      llmEndpointId: undefined,
      llmModel: 'claude-opus-5-5',
    });
    renderWithProviders(
      <BotBuilderForm mode="edit" workspace={workspace} bot={claudeBot} />,
    );
    const gatewaySelect = await screen.findByLabelText(
      messages.builder.gatewayLabel,
    );
    await waitFor(() => expect(gatewaySelect).toHaveValue('gw-1'));
    fireEvent.change(gatewaySelect, { target: { value: '' } });
    fireEvent.change(screen.getByLabelText(messages.builder.modelLabel), {
      target: { value: 'claude-opus-5-5' },
    });
    fireEvent.submit(gatewaySelect.closest('form') as HTMLFormElement);
    await waitFor(() => expect(updateBot).toHaveBeenCalled());
    const body = vi.mocked(updateBot).mock.calls[0]![2];
    expect(body).toMatchObject({
      llmProvider: 'anthropic',
      llmModel: 'claude-opus-5-5',
      clearLlmEndpoint: true,
    });
    expect(body).not.toHaveProperty('llmEndpointId');
  });

  it('explains when the gateway lacks the agent protocol', async () => {
    vi.mocked(createBot).mockRejectedValue(
      new ApiClientError(400, 'llm_endpoint.protocol_unsupported', 'nope'),
    );
    renderWithProviders(<BotBuilderForm mode="create" workspace={workspace} />);
    fireEvent.change(screen.getByLabelText(messages.builder.nameLabel), {
      target: { value: 'Claude' },
    });
    const gatewaySelect = await screen.findByLabelText(
      messages.builder.gatewayLabel,
    );
    fireEvent.change(gatewaySelect, { target: { value: 'gw-1' } });
    const modelSelect = screen.getByLabelText(messages.builder.modelLabel);
    await waitFor(() =>
      expect(
        within(modelSelect).getByRole('option', {
          name: 'anthropic/claude-opus-5-5',
        }),
      ).toBeEnabled(),
    );
    fireEvent.change(modelSelect, {
      target: { value: 'anthropic/claude-opus-5-5' },
    });
    fireEvent.submit(gatewaySelect.closest('form') as HTMLFormElement);
    expect(
      await screen.findByText(messages.errors.llmEndpointProtocolUnsupported),
    ).toBeInTheDocument();
  });
});
