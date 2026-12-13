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
import {
  createBot,
  listLLMEndpointModels,
  listLLMEndpoints,
  listModelPrices,
  updateBot,
} from '@/lib/api-client';
import type { Bot, WorkspaceSummary } from '@/types/api';
import messages from '../../messages/en.json';

vi.mock('next/navigation', () => ({ useRouter: () => ({ push: vi.fn() }) }));
vi.mock('@/context/AuthContext', () => ({
  useAuth: () => ({ user: { id: 'owner' } }),
}));
vi.mock('@/lib/api-client', () => ({
  createBot: vi.fn(),
  listModelPrices: vi.fn(),
  listLLMEndpoints: vi.fn(),
  listLLMEndpointModels: vi.fn(),
  updateBot: vi.fn(),
  deleteBot: vi.fn(),
}));

const b = messages.builder;
const workspace: WorkspaceSummary = {
  id: 'ws',
  name: 'Team',
  slug: 'team',
  defaultDriver: 'docker',
  defaultLocale: 'en',
  role: 'owner',
  createdAt: '',
};
const yoda: Bot = {
  id: 'bot',
  workspaceId: 'ws',
  ownerUserId: 'owner',
  name: 'Yoda',
  description: '',
  avatarSeed: 'yoda',
  llmMode: 'cli',
  llmProvider: 'anthropic',
  llmModel: 'claude-opus-5-5',
  summaryModel: '',
  summaryEffort: 'default',
  driverType: 'docker',
  replyLanguage: 'en',
  turnTimeoutMinutes: 10,
  status: 'idle',
  mood: 'idle',
  createdAt: '',
  updatedAt: '',
};
const free = {
  inputMicrosPerMillion: 0,
  outputMicrosPerMillion: 0,
  cacheMicrosPerMillion: 0,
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

function summarySelect() {
  return screen.getByLabelText(b.summaryModelLabel);
}

beforeEach(() => {
  vi.mocked(listModelPrices).mockResolvedValue({
    prices: [
      { provider: 'anthropic', model: 'claude-opus-5-5', ...free },
      { provider: 'anthropic', model: 'claude-haiku-5-5', ...free },
      { provider: 'openai', model: 'gpt-5', ...free },
      { provider: 'openai-compatible', model: 'qwen2.5:7b', ...free },
    ],
  });
  vi.mocked(listLLMEndpoints).mockResolvedValue({
    endpoints: [
      {
        id: 'ep',
        workspaceId: 'ws',
        name: 'Local',
        baseUrl: 'http://localhost:1234/v1',
        hasApiKey: false,
        openaiResponses: false,
        authHeader: 'authorization',
        tokenStatus: 'none',
        botCount: 0,
        createdAt: '',
        updatedAt: '',
      },
    ],
  });
  vi.mocked(listLLMEndpointModels).mockResolvedValue({
    models: ['qwen2.5:7b', 'unpriced-model'],
  });
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe('context summary settings', () => {
  it('offers priced models of the bot provider and saves model and effort', async () => {
    vi.mocked(updateBot).mockResolvedValue({
      ...yoda,
      summaryModel: 'claude-haiku-5-5',
      summaryEffort: 'low',
    });
    renderBuilder(
      <BotBuilderForm mode="edit" workspace={workspace} bot={yoda} />,
    );

    const model = summarySelect();
    await waitFor(() =>
      expect(
        within(model).getByRole('option', { name: 'claude-haiku-5-5' }),
      ).toBeInTheDocument(),
    );
    // Other providers' models would use a credential the bot does not have.
    expect(within(model).queryByRole('option', { name: 'gpt-5' })).toBeNull();
    const effort = screen.getByLabelText(b.summaryEffortLabel);
    expect(effort).toBeDisabled();

    fireEvent.change(model, { target: { value: 'claude-haiku-5-5' } });
    expect(effort).toBeEnabled();
    fireEvent.change(effort, { target: { value: 'low' } });
    fireEvent.submit(model.closest('form') as HTMLFormElement);

    await waitFor(() => expect(updateBot).toHaveBeenCalledTimes(1));
    expect(updateBot).toHaveBeenCalledWith(
      'ws',
      'bot',
      expect.objectContaining({
        summaryModel: 'claude-haiku-5-5',
        summaryEffort: 'low',
      }),
    );
  });

  it('turning summaries off resets the effort', async () => {
    const configured = {
      ...yoda,
      summaryModel: 'claude-haiku-5-5',
      summaryEffort: 'high' as const,
    };
    vi.mocked(updateBot).mockResolvedValue({ ...yoda });
    renderBuilder(
      <BotBuilderForm mode="edit" workspace={workspace} bot={configured} />,
    );
    await waitFor(() =>
      expect(summarySelect()).toHaveValue('claude-haiku-5-5'),
    );
    expect(screen.getByLabelText(b.summaryEffortLabel)).toHaveValue('high');

    fireEvent.change(summarySelect(), { target: { value: '' } });
    expect(screen.getByLabelText(b.summaryEffortLabel)).toHaveValue('default');
    fireEvent.submit(summarySelect().closest('form') as HTMLFormElement);
    await waitFor(() => expect(updateBot).toHaveBeenCalledTimes(1));
    expect(updateBot).toHaveBeenCalledWith(
      'ws',
      'bot',
      expect.objectContaining({ summaryModel: '', summaryEffort: 'default' }),
    );
  });

  it('keeps a saved summary model without a price visible but not selectable', async () => {
    renderBuilder(
      <BotBuilderForm
        mode="edit"
        workspace={workspace}
        bot={{ ...yoda, summaryModel: 'claude-retired' }}
      />,
    );
    await waitFor(() =>
      expect(
        within(summarySelect()).getByRole('option', { name: 'claude-retired' }),
      ).toBeDisabled(),
    );
  });

  it('resets the summary model when the provider changes', async () => {
    renderBuilder(
      <BotBuilderForm
        mode="edit"
        workspace={workspace}
        bot={{ ...yoda, summaryModel: 'claude-haiku-5-5' }}
      />,
    );
    await waitFor(() =>
      expect(summarySelect()).toHaveValue('claude-haiku-5-5'),
    );
    fireEvent.change(screen.getByLabelText(b.agentLabel), {
      target: { value: 'openai' },
    });
    expect(summarySelect()).toHaveValue('');
    await waitFor(() =>
      expect(
        within(summarySelect()).getByRole('option', { name: 'gpt-5' }),
      ).toBeInTheDocument(),
    );
  });

  it('offers Google priced models and effort for google-cloud', async () => {
    vi.mocked(listModelPrices).mockResolvedValue({
      prices: [{ provider: 'google', model: 'gemini-3.8-flash', ...free }],
    });
    vi.mocked(createBot).mockResolvedValue(yoda);
    renderBuilder(<BotBuilderForm mode="create" workspace={workspace} />);
    fireEvent.change(screen.getByLabelText(b.agentLabel), {
      target: { value: 'google-cloud' },
    });
    await waitFor(() =>
      expect(
        within(summarySelect()).getByRole('option', {
          name: 'gemini-3.8-flash',
        }),
      ).toBeInTheDocument(),
    );
    expect(screen.getByLabelText(b.summaryEffortLabel)).toBeInTheDocument();
  });

  it('takes a free-text summary model without effort for google-acp', async () => {
    vi.mocked(createBot).mockResolvedValue(yoda);
    renderBuilder(<BotBuilderForm mode="create" workspace={workspace} />);
    fireEvent.change(screen.getByLabelText(b.nameLabel), {
      target: { value: 'Gem' },
    });
    fireEvent.change(screen.getByLabelText(b.agentLabel), {
      target: { value: 'google-acp' },
    });
    fireEvent.change(screen.getByLabelText(b.modelLabel), {
      target: { value: 'Gemini 3.8 Pro' },
    });
    fireEvent.change(summarySelect(), {
      target: { value: ' Gemini 3.8 Flash (Low) ' },
    });
    expect(screen.queryByLabelText(b.summaryEffortLabel)).toBeNull();
    fireEvent.submit(summarySelect().closest('form') as HTMLFormElement);
    await waitFor(() => expect(createBot).toHaveBeenCalledTimes(1));
    expect(createBot).toHaveBeenCalledWith(
      'ws',
      expect.objectContaining({
        llmProvider: 'google-acp',
        summaryModel: 'Gemini 3.8 Flash (Low)',
        summaryEffort: 'default',
      }),
    );
  });

  it('offers no effort for workspace endpoints', async () => {
    renderBuilder(
      <BotBuilderForm
        mode="edit"
        workspace={workspace}
        bot={{
          ...yoda,
          llmProvider: 'openai-compatible',
          llmModel: 'qwen2.5:7b',
          llmEndpointId: 'ep',
          llmImageInput: false,
        }}
      />,
    );
    await waitFor(() =>
      expect(
        within(summarySelect()).getByRole('option', { name: 'qwen2.5:7b' }),
      ).toBeInTheDocument(),
    );
    // Unpriced endpoint models are not offered for summaries.
    expect(
      within(summarySelect()).queryByRole('option', { name: /unpriced-model/ }),
    ).toBeNull();
    expect(screen.queryByLabelText(b.summaryEffortLabel)).toBeNull();
  });

  it('is read-only for people who cannot manage the bot', () => {
    renderBuilder(
      <BotBuilderForm
        mode="edit"
        workspace={{ ...workspace, role: 'viewer' }}
        bot={{ ...yoda, summaryModel: 'claude-haiku-5-5' }}
      />,
    );
    expect(summarySelect()).toBeDisabled();
    expect(screen.getByLabelText(b.summaryEffortLabel)).toBeDisabled();
  });
});
