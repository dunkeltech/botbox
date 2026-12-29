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
  llmEffort: 'high',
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

function renderForm(bot?: Bot, role: WorkspaceSummary['role'] = 'owner') {
  render(
    <NextIntlClientProvider locale="en" messages={messages}>
      <QueryClientProvider client={new QueryClient()}>
        <BotBuilderForm
          mode={bot ? 'edit' : 'create'}
          workspace={{ ...workspace, role }}
          bot={bot}
        />
      </QueryClientProvider>
    </NextIntlClientProvider>,
  );
}

const effort = () => screen.getByLabelText(b.effortLabel);
const change = (label: string, value: string) =>
  fireEvent.change(screen.getByLabelText(label), { target: { value } });
const submit = () =>
  fireEvent.submit(
    screen.getByLabelText(b.modelLabel).closest('form') as HTMLFormElement,
  );

beforeEach(() => {
  vi.mocked(listModelPrices).mockResolvedValue({
    prices: [
      { provider: 'anthropic', model: 'claude-opus-5-5', ...free },
      { provider: 'openai', model: 'gpt-5', ...free },
    ],
  });
  vi.mocked(listLLMEndpoints).mockResolvedValue({ endpoints: [] });
  vi.mocked(listLLMEndpointModels).mockResolvedValue({ models: [] });
  vi.mocked(createBot).mockResolvedValue(yoda);
});

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe('bot effort setting', () => {
  it('creates a bot with the chosen effort', async () => {
    renderForm();
    expect(effort()).toHaveValue('default');
    expect(
      within(effort())
        .getAllByRole('option')
        .map((option) => option.textContent),
    ).toEqual(Object.values(b.efforts));
    change(b.nameLabel, 'Yoda');
    // The summary model select lists the same models.
    await within(screen.getByLabelText(b.modelLabel)).findByRole('option', {
      name: 'claude-opus-5-5',
    });
    change(b.modelLabel, 'claude-opus-5-5');
    change(b.effortLabel, 'max');
    submit();
    await waitFor(() =>
      expect(createBot).toHaveBeenCalledWith(
        'ws',
        expect.objectContaining({ llmEffort: 'max' }),
      ),
    );
  });

  it('saves a new effort without changing the model', async () => {
    vi.mocked(updateBot).mockResolvedValue({ ...yoda, llmEffort: 'low' });
    renderForm(yoda);
    expect(effort()).toHaveValue('high');
    change(b.effortLabel, 'low');
    submit();
    await waitFor(() => expect(updateBot).toHaveBeenCalledTimes(1));
    const request = vi.mocked(updateBot).mock.calls[0]?.[2];
    expect(request).toMatchObject({ llmEffort: 'low' });
    expect(request).not.toHaveProperty('llmModel');
    await screen.findByText(b.savedBanner);
    expect(effort()).toHaveValue('low');
  });

  it('resets the effort for another provider and restores it', () => {
    renderForm(yoda);
    change(b.agentLabel, 'openai');
    expect(effort()).toHaveValue('default');
    change(b.agentLabel, 'anthropic');
    expect(effort()).toHaveValue('high');
  });

  it('offers no effort where the agent has none', async () => {
    vi.mocked(updateBot).mockResolvedValue({ ...yoda, llmEffort: 'default' });
    renderForm(yoda);
    change(b.agentLabel, 'openai-compatible');
    expect(screen.queryByLabelText(b.effortLabel)).toBeNull();
    change(b.agentLabel, 'google-acp');
    expect(screen.queryByLabelText(b.effortLabel)).toBeNull();
    change(b.modelLabel, 'Gemini 3.8 Pro');
    submit();
    await waitFor(() =>
      expect(updateBot).toHaveBeenCalledWith(
        'ws',
        'bot',
        expect.objectContaining({ llmEffort: 'default' }),
      ),
    );
  });

  it('is read-only for people who cannot manage the bot', () => {
    renderForm(yoda, 'viewer');
    expect(effort()).toBeDisabled();
  });
});
