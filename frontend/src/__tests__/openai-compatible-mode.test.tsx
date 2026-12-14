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
  deleteLLMEndpoint,
  listLLMEndpointModels,
  listLLMEndpoints,
  listModelPrices,
  updateBot,
  updateLLMEndpoint,
} from '@/lib/api-client';
import type { Bot, LLMEndpoint, WorkspaceSummary } from '@/types/api';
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
  usePathname: () => '/bots/new',
  useParams: () => ({}),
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
  name: 'Local Lab',
  slug: 'local-lab',
  defaultDriver: 'docker',
  defaultLocale: 'en',
  role: 'owner',
  createdAt: '2026-12-08T00:00:00Z',
};

const lmStudio: LLMEndpoint = {
  id: 'ep-1',
  workspaceId: 'ws-1',
  name: 'LM Studio',
  baseUrl: 'http://localhost:1234/v1',
  hasApiKey: false,
  openaiResponses: false,
  authHeader: 'authorization',
  tokenStatus: 'none',
  botCount: 0,
  createdAt: '2026-12-08T00:00:00Z',
  updatedAt: '2026-12-08T00:00:00Z',
};

const ollama: LLMEndpoint = {
  ...lmStudio,
  id: 'ep-2',
  name: 'Ollama',
  baseUrl: 'http://localhost:11434/v1',
  hasApiKey: true,
  botCount: 2,
};

const endpointBot: Bot = {
  id: 'bot-1',
  workspaceId: 'ws-1',
  ownerUserId: 'owner-1',
  name: 'Local',
  description: '',
  avatarSeed: 'local',
  llmMode: 'cli',
  llmProvider: 'openai-compatible',
  llmModel: 'qwen2.5-coder:7b',
  llmEndpointId: 'ep-1',
  llmContextWindow: 65536,
  llmImageInput: false,
  driverType: 'docker',
  replyLanguage: 'en',
  turnTimeoutMinutes: 10,
  status: 'idle',
  mood: 'idle',
  createdAt: '2026-12-08T00:00:00Z',
  updatedAt: '2026-12-08T00:00:00Z',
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
        provider: 'openai-compatible',
        model: 'qwen2.5-coder:7b',
        ...zeroPrice,
      },
      { provider: 'openai', model: 'gpt-5', ...zeroPrice },
    ],
  });
  vi.mocked(listLLMEndpoints).mockResolvedValue({ endpoints: [lmStudio] });
  vi.mocked(listLLMEndpointModels).mockResolvedValue({
    models: ['qwen2.5-coder:7b', 'thinkingmachines/inkling-2-mini'],
  });
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe('openai-compatible provider in the bot builder', () => {
  it('requires an endpoint, offers only priced endpoint models, and sends endpoint settings', async () => {
    vi.mocked(createBot).mockResolvedValue(endpointBot);
    renderWithProviders(<BotBuilderForm mode="create" workspace={workspace} />);

    fireEvent.change(screen.getByLabelText(messages.builder.nameLabel), {
      target: { value: 'Local Helper' },
    });
    const providerSelect = screen.getByLabelText(messages.builder.agentLabel);
    fireEvent.change(providerSelect, {
      target: { value: 'openai-compatible' },
    });
    const form = providerSelect.closest('form') as HTMLFormElement;

    const endpointSelect = await screen.findByLabelText(
      messages.builder.endpointLabel,
    );
    await waitFor(() => expect(endpointSelect).toBeEnabled());
    // No endpoint chosen: the model list stays closed and nothing is sent.
    expect(screen.getByLabelText(messages.builder.modelLabel)).toBeDisabled();
    fireEvent.submit(form);
    expect(createBot).not.toHaveBeenCalled();

    fireEvent.change(endpointSelect, { target: { value: 'ep-1' } });
    await waitFor(() =>
      expect(
        modelOptions().getByRole('option', { name: 'qwen2.5-coder:7b' }),
      ).toBeEnabled(),
    );
    expect(listLLMEndpointModels).toHaveBeenCalledWith('ws-1', 'ep-1');
    // Models without a price are listed but cannot be selected.
    expect(
      await modelOptions().findByRole('option', {
        name: 'thinkingmachines/inkling-2-mini (no price)',
      }),
    ).toBeDisabled();
    expect(
      screen.getByText(messages.builder.endpointModelNeedsPrice),
    ).toBeInTheDocument();
    expect(
      screen.getByRole('link', { name: messages.builder.openModelPrices }),
    ).toHaveAttribute('href', '/settings/budgets#model-prices');
    // Prices of other providers never appear as endpoint models.
    expect(modelOptions().queryByRole('option', { name: 'gpt-5' })).toBeNull();

    fireEvent.change(screen.getByLabelText(messages.builder.modelLabel), {
      target: { value: 'qwen2.5-coder:7b' },
    });
    const contextInput = screen.getByLabelText(
      messages.builder.contextWindowLabel,
    );
    for (const invalid of ['1024', '2000001', '12k', '-4096']) {
      fireEvent.change(contextInput, { target: { value: invalid } });
      fireEvent.submit(form);
    }
    expect(
      await screen.findByText(messages.builder.contextWindowInvalid),
    ).toBeInTheDocument();
    expect(createBot).not.toHaveBeenCalled();

    fireEvent.change(contextInput, { target: { value: '65536' } });
    fireEvent.click(screen.getByLabelText(messages.builder.imageInputLabel));
    fireEvent.submit(form);
    await waitFor(() =>
      expect(createBot).toHaveBeenCalledWith(
        'ws-1',
        expect.objectContaining({
          llmProvider: 'openai-compatible',
          llmModel: 'qwen2.5-coder:7b',
          llmEndpointId: 'ep-1',
          llmContextWindow: 65536,
          llmImageInput: true,
        }),
      ),
    );

    // Other providers never send endpoint fields.
    vi.mocked(createBot).mockClear();
    fireEvent.change(providerSelect, { target: { value: 'openai' } });
    expect(screen.queryByLabelText(messages.builder.endpointLabel)).toBeNull();
    await waitFor(() =>
      expect(
        modelOptions().getByRole('option', { name: 'gpt-5' }),
      ).toBeEnabled(),
    );
    fireEvent.change(screen.getByLabelText(messages.builder.modelLabel), {
      target: { value: 'gpt-5' },
    });
    fireEvent.submit(form);
    await waitFor(() => expect(createBot).toHaveBeenCalledTimes(1));
    const sent = vi.mocked(createBot).mock.calls[0]?.[1];
    expect(sent?.llmEndpointId).toBeUndefined();
    expect(sent?.llmContextWindow).toBeUndefined();
    expect(sent?.llmImageInput).toBeUndefined();
  });

  it('keeps working when the endpoint cannot list its models', async () => {
    vi.mocked(listLLMEndpointModels).mockRejectedValue(
      new ApiClientError(502, 'llm_endpoint.unreachable', 'down'),
    );
    renderWithProviders(<BotBuilderForm mode="create" workspace={workspace} />);
    fireEvent.change(screen.getByLabelText(messages.builder.agentLabel), {
      target: { value: 'openai-compatible' },
    });
    const endpointSelect = await screen.findByLabelText(
      messages.builder.endpointLabel,
    );
    await waitFor(() => expect(endpointSelect).toBeEnabled());
    fireEvent.change(endpointSelect, { target: { value: 'ep-1' } });
    expect(
      await screen.findByText(messages.builder.endpointModelsError),
    ).toBeInTheDocument();
    // Priced models stay selectable without the endpoint's list.
    expect(
      modelOptions().getByRole('option', { name: 'qwen2.5-coder:7b' }),
    ).toBeEnabled();
  });

  it('shows how to add an endpoint when the workspace has none', async () => {
    vi.mocked(listLLMEndpoints).mockResolvedValue({ endpoints: [] });
    renderWithProviders(<BotBuilderForm mode="create" workspace={workspace} />);
    fireEvent.change(screen.getByLabelText(messages.builder.agentLabel), {
      target: { value: 'openai-compatible' },
    });
    expect(
      await screen.findByText(messages.builder.endpointsEmpty),
    ).toBeInTheDocument();
    expect(
      screen.getByRole('link', { name: messages.builder.openLLMEndpoints }),
    ).toHaveAttribute('href', '/settings/integrations#llm-endpoints');
    expect(
      screen.getByLabelText(messages.builder.endpointLabel),
    ).toBeDisabled();
  });

  it('edits endpoint settings without resending an unchanged model and stays read-only for viewers', async () => {
    vi.mocked(listLLMEndpoints).mockResolvedValue({
      endpoints: [lmStudio, ollama],
    });
    vi.mocked(updateBot).mockResolvedValue({
      ...endpointBot,
      llmImageInput: true,
    });
    renderWithProviders(
      <BotBuilderForm mode="edit" workspace={workspace} bot={endpointBot} />,
    );
    const contextInput = screen.getByLabelText(
      messages.builder.contextWindowLabel,
    );
    expect(contextInput).toHaveValue('65536');
    fireEvent.click(screen.getByLabelText(messages.builder.imageInputLabel));
    fireEvent.submit(contextInput.closest('form') as HTMLFormElement);
    await waitFor(() =>
      expect(updateBot).toHaveBeenCalledWith(
        'ws-1',
        'bot-1',
        expect.objectContaining({
          llmProvider: 'openai-compatible',
          llmModel: 'qwen2.5-coder:7b',
          llmEndpointId: 'ep-1',
          llmContextWindow: 65536,
          llmImageInput: true,
        }),
      ),
    );

    cleanup();
    vi.mocked(listLLMEndpointModels).mockClear();
    renderWithProviders(
      <BotBuilderForm
        mode="edit"
        workspace={{ ...workspace, role: 'viewer' }}
        bot={endpointBot}
      />,
    );
    expect(
      screen.getByLabelText(messages.builder.contextWindowLabel),
    ).toBeDisabled();
    expect(
      screen.getByLabelText(messages.builder.imageInputLabel),
    ).toBeDisabled();
    expect(
      screen.getByLabelText(messages.builder.endpointLabel),
    ).toBeDisabled();
    expect(listLLMEndpointModels).not.toHaveBeenCalled();
  });
});

describe('LLM endpoints settings panel', () => {
  it('lets admins add, test, and edit endpoints with a write-only key', async () => {
    vi.mocked(createLLMEndpoint).mockResolvedValue({
      ...lmStudio,
      id: 'ep-3',
      name: 'vLLM',
      baseUrl: 'https://vllm.example.org/v1',
      hasApiKey: true,
    });
    vi.mocked(updateLLMEndpoint).mockResolvedValue({
      ...lmStudio,
      hasApiKey: false,
    });
    renderWithProviders(<LLMEndpointsPanel workspaceId="ws-1" role="admin" />);
    expect(await screen.findByText('LM Studio')).toBeInTheDocument();
    expect(screen.getByText('http://localhost:1234/v1')).toBeInTheDocument();

    const addForm = screen.getByRole('form', {
      name: messages.llmEndpoints.addTitle,
    });
    fireEvent.change(
      within(addForm).getByLabelText(messages.llmEndpoints.name),
      { target: { value: 'vLLM' } },
    );
    fireEvent.change(
      within(addForm).getByLabelText(messages.llmEndpoints.baseUrl),
      { target: { value: 'https://vllm.example.org/v1' } },
    );
    const keyInput = within(addForm).getByLabelText(
      messages.llmEndpoints.apiKey,
    );
    expect(keyInput).toHaveAttribute('type', 'password');
    fireEvent.change(keyInput, { target: { value: 'sk-vllm-secret' } });
    fireEvent.submit(addForm);
    await waitFor(() =>
      expect(createLLMEndpoint).toHaveBeenCalledWith('ws-1', {
        name: 'vLLM',
        baseUrl: 'https://vllm.example.org/v1',
        apiKey: 'sk-vllm-secret',
        openaiResponses: false,
      }),
    );
    expect(await screen.findByText('vLLM')).toBeInTheDocument();
    expect(keyInput).toHaveValue('');
    expect(screen.queryByText('sk-vllm-secret')).toBeNull();

    fireEvent.click(
      screen.getByRole('button', { name: 'Test connection to LM Studio' }),
    );
    expect(
      await screen.findByText('thinkingmachines/inkling-2-mini'),
    ).toBeInTheDocument();
    expect(listLLMEndpointModels).toHaveBeenCalledWith('ws-1', 'ep-1');

    fireEvent.click(screen.getByRole('button', { name: 'Edit LM Studio' }));
    const editForm = screen.getByRole('form', { name: 'Edit LM Studio' });
    fireEvent.change(
      within(editForm).getByLabelText(messages.llmEndpoints.name),
      { target: { value: 'LM Studio Mac' } },
    );
    fireEvent.submit(editForm);
    await waitFor(() =>
      expect(updateLLMEndpoint).toHaveBeenCalledWith('ws-1', 'ep-1', {
        name: 'LM Studio Mac',
        baseUrl: 'http://localhost:1234/v1',
        anthropicBaseUrl: '',
        geminiBaseUrl: '',
        openaiResponses: false,
        authHeader: 'authorization',
        anthropicSubscriptionHeader: '',
      }),
    );
  });

  it('explains failures and blocks removal of endpoints that bots use', async () => {
    vi.mocked(listLLMEndpoints).mockResolvedValue({
      endpoints: [lmStudio, ollama],
    });
    vi.mocked(listLLMEndpointModels).mockRejectedValue(
      new ApiClientError(502, 'llm_endpoint.unreachable', 'down'),
    );
    vi.mocked(createLLMEndpoint).mockRejectedValue(
      new ApiClientError(400, 'validation_error', 'bad url'),
    );
    vi.mocked(deleteLLMEndpoint).mockResolvedValue(undefined);
    renderWithProviders(<LLMEndpointsPanel workspaceId="ws-1" role="owner" />);
    expect(await screen.findByText('Ollama')).toBeInTheDocument();
    expect(
      screen.getByRole('button', { name: 'Remove Ollama' }),
    ).toBeDisabled();
    expect(
      screen.getByText(messages.llmEndpoints.inUseHint),
    ).toBeInTheDocument();

    fireEvent.click(
      screen.getByRole('button', { name: 'Test connection to LM Studio' }),
    );
    expect(
      await screen.findByText(messages.llmEndpoints.testFailed),
    ).toBeInTheDocument();

    const addForm = screen.getByRole('form', {
      name: messages.llmEndpoints.addTitle,
    });
    fireEvent.change(
      within(addForm).getByLabelText(messages.llmEndpoints.name),
      { target: { value: 'Metadata' } },
    );
    fireEvent.change(
      within(addForm).getByLabelText(messages.llmEndpoints.baseUrl),
      { target: { value: 'http://169.254.169.254' } },
    );
    fireEvent.submit(addForm);
    expect(
      await screen.findByText(messages.llmEndpoints.errorValidation),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Remove LM Studio' }));
    await waitFor(() =>
      expect(deleteLLMEndpoint).toHaveBeenCalledWith('ws-1', 'ep-1'),
    );
    await waitFor(() => expect(screen.queryByText('LM Studio')).toBeNull());
  });

  it('is read-only for members and viewers and hides on missing routes', async () => {
    for (const role of ['member', 'viewer'] as const) {
      renderWithProviders(<LLMEndpointsPanel workspaceId="ws-1" role={role} />);
      expect(await screen.findByText('LM Studio')).toBeInTheDocument();
      expect(
        screen.queryByRole('form', { name: messages.llmEndpoints.addTitle }),
      ).toBeNull();
      expect(
        screen.queryByRole('button', { name: 'Edit LM Studio' }),
      ).toBeNull();
      expect(
        screen.queryByRole('button', { name: 'Test connection to LM Studio' }),
      ).toBeNull();
      cleanup();
    }

    vi.mocked(listLLMEndpoints).mockRejectedValue(
      new ApiClientError(404, 'not_found', 'missing'),
    );
    const { container } = renderWithProviders(
      <LLMEndpointsPanel workspaceId="ws-1" role="owner" ignoreMissing />,
    );
    await waitFor(() => expect(container).toBeEmptyDOMElement());
  });
});
