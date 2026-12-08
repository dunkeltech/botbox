// SPDX-License-Identifier: AGPL-3.0-only

import {
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { StopTurnButton } from '@/components/chat/StopTurnButton';
import { requestJson } from '@/lib/api-client';
import messages from '../../messages/en.json';

vi.mock('@/lib/api-client', () => ({ requestJson: vi.fn() }));

const request = vi.mocked(requestJson);

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.resetAllMocks();
});

describe('StopTurnButton', () => {
  it('shows Force stop when stopRequested is already true and calls forcePath', async () => {
    request.mockResolvedValueOnce(undefined);
    const refresh = vi.fn().mockResolvedValue(undefined);
    render(
      <NextIntlClientProvider locale="en" messages={messages}>
        <StopTurnButton
          path="/api/workspaces/ws/conversations/conv/turns/turn-1/stop"
          forcePath="/api/workspaces/ws/conversations/conv/turns/turn-1/force-stop"
          requested
          refresh={refresh}
          botName="Babu Frik"
        />
      </NextIntlClientProvider>,
    );

    const stopping = screen.getByRole('button', {
      name: 'Stopping Babu Frik…',
    });
    expect(stopping).toBeDisabled();

    const force = screen.getByRole('button', {
      name: 'Force stop response from Babu Frik',
    });
    expect(force).toBeEnabled();
    fireEvent.click(force);

    await waitFor(() =>
      expect(request).toHaveBeenCalledWith(
        '/api/workspaces/ws/conversations/conv/turns/turn-1/force-stop',
        { method: 'POST' },
      ),
    );
    expect(refresh).toHaveBeenCalled();
  });

  it('reveals Force stop after waiting on Stopping and surfaces failures', async () => {
    vi.useFakeTimers();
    request
      .mockResolvedValueOnce(undefined)
      .mockRejectedValueOnce(new Error('network error'));
    const refresh = vi.fn().mockResolvedValue(undefined);
    render(
      <NextIntlClientProvider locale="en" messages={messages}>
        <StopTurnButton
          path="/api/workspaces/ws/groups/grp/turns/turn-2/stop"
          refresh={refresh}
        />
      </NextIntlClientProvider>,
    );

    fireEvent.click(screen.getByRole('button', { name: 'Stop response' }));
    await act(async () => {
      await Promise.resolve();
    });
    expect(
      screen.queryByRole('button', { name: 'Force stop' }),
    ).not.toBeInTheDocument();

    act(() => {
      vi.advanceTimersByTime(3000);
    });
    const force = screen.getByRole('button', { name: 'Force stop' });
    fireEvent.click(force);
    await act(async () => {
      await Promise.resolve();
    });

    expect(
      screen.getByText(messages.chat.forceStopTurnFailed),
    ).toBeInTheDocument();
  });
});
