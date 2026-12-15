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
import { useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { SecretEditModal } from '@/components/secrets/SecretEditModal';
import { setAccessToken } from '@/lib/api-client';
import type { SecretMetadata } from '@/types/api';
import enMessages from '../../messages/en.json';

function resolveFetchUrl(input: RequestInfo | URL): string {
  if (typeof input === 'string') return input;
  if (input instanceof URL) return input.toString();
  return input.url;
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  });
}

function makeSecret(overrides: Partial<SecretMetadata> = {}): SecretMetadata {
  return {
    id: 'sec-1',
    workspaceId: 'ws-1',
    botId: null,
    scope: 'workspace',
    name: 'GITHUB_TOKEN',
    domainMatch: 'api.github.com',
    matchSubdomains: false,
    pathPrefix: '',
    authScheme: 'bearer',
    headerName: 'Authorization',
    username: '',
    maskedPreview: 'ghp_••••abcd',
    usedCount: 2,
    lastUsedAt: null,
    createdAt: '2026-12-01T10:00:00Z',
    updatedAt: '2026-12-01T10:00:00Z',
    ...overrides,
  };
}

function renderModal(
  secret: SecretMetadata | null,
  options: {
    botId?: string;
    onClose?: () => void;
    onSaved?: (updated: SecretMetadata) => void | Promise<void>;
  } = {},
) {
  return render(
    <NextIntlClientProvider locale="en" messages={enMessages}>
      <SecretEditModal
        secret={secret}
        workspaceId="ws-1"
        botId={options.botId}
        onClose={options.onClose ?? vi.fn()}
        onSaved={options.onSaved ?? vi.fn()}
      />
    </NextIntlClientProvider>,
  );
}

beforeEach(() => {
  setAccessToken('jwt-test-token');
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  setAccessToken(null);
});

describe('SecretEditModal', () => {
  it('rotates a workspace secret value with reveal toggle without leaking plaintext', async () => {
    const updatedSecret = makeSecret({
      maskedPreview: 'ghp_••••9999',
      domainMatch: 'api.enterprise.github.com',
    });
    const fetchCalls: Array<{ url: string; method: string; body: string }> = [];

    vi.stubGlobal(
      'fetch',
      vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const url = resolveFetchUrl(input);
        const method = (init?.method ?? 'GET').toUpperCase();
        const body = typeof init?.body === 'string' ? init.body : '';
        fetchCalls.push({ url, method, body });
        return Promise.resolve(jsonResponse(updatedSecret, 200));
      }),
    );

    const onClose = vi.fn();
    const onSaved = vi.fn();
    renderModal(makeSecret(), { onClose, onSaved });

    const dialog = screen.getByRole('dialog');
    expect(within(dialog).getByText('Workspace')).toBeInTheDocument();
    expect(within(dialog).getByText('ghp_••••abcd')).toBeInTheDocument();

    const valueInput = within(dialog).getByLabelText<HTMLInputElement>(
      enMessages.secrets.valueReplaceLabel,
    );
    expect(valueInput.value).toBe('');
    expect(valueInput.type).toBe('password');

    const toggleButton = within(dialog).getByRole('button', {
      name: enMessages.secrets.showSecretValue,
    });
    expect(toggleButton).toHaveAttribute('aria-pressed', 'false');
    fireEvent.click(toggleButton);
    expect(valueInput.type).toBe('text');
    expect(
      within(dialog).getByRole('button', {
        name: enMessages.secrets.hideSecretValue,
      }),
    ).toHaveAttribute('aria-pressed', 'true');

    fireEvent.change(valueInput, {
      target: { value: 'ghp_brand_new_rotated_token_9999' },
    });
    fireEvent.change(
      within(dialog).getByLabelText(enMessages.secrets.domainLabel),
      { target: { value: 'API.Enterprise.GitHub.com' } },
    );

    fireEvent.click(
      within(dialog).getByRole('button', {
        name: enMessages.secrets.updateSubmit,
      }),
    );

    await waitFor(() => {
      expect(onSaved).toHaveBeenCalledWith(updatedSecret);
      expect(onClose).toHaveBeenCalledTimes(1);
    });

    expect(fetchCalls).toHaveLength(1);
    expect(fetchCalls[0]?.url).toBe('/api/workspaces/ws-1/secrets/sec-1');
    expect(fetchCalls[0]?.method).toBe('PUT');
    expect(JSON.parse(fetchCalls[0]?.body ?? '{}')).toEqual({
      name: 'GITHUB_TOKEN',
      domainMatch: 'api.enterprise.github.com',
      matchSubdomains: false,
      pathPrefix: '',
      authScheme: 'bearer',
      value: 'ghp_brand_new_rotated_token_9999',
    });
    expect(document.body.textContent).not.toContain(
      'ghp_brand_new_rotated_token_9999',
    );
  });

  it('updates a bot secret value via the bot secrets endpoint', async () => {
    const botSecret = makeSecret({
      id: 'sec-bot-1',
      botId: 'bot-42',
      scope: 'bot',
      name: 'DEPLOY_TOKEN',
      maskedPreview: 'dep_••••1111',
    });
    const updatedBotSecret = makeSecret({
      ...botSecret,
      maskedPreview: 'dep_••••2222',
    });
    const fetchCalls: Array<{ url: string; method: string; body: string }> = [];

    vi.stubGlobal(
      'fetch',
      vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const url = resolveFetchUrl(input);
        const method = (init?.method ?? 'GET').toUpperCase();
        const body = typeof init?.body === 'string' ? init.body : '';
        fetchCalls.push({ url, method, body });
        return Promise.resolve(jsonResponse(updatedBotSecret, 200));
      }),
    );

    const onClose = vi.fn();
    const onSaved = vi.fn();
    renderModal(botSecret, { botId: 'bot-42', onClose, onSaved });

    const dialog = screen.getByRole('dialog');
    expect(within(dialog).getByText('Bot only')).toBeInTheDocument();

    fireEvent.change(
      within(dialog).getByLabelText(enMessages.secrets.valueReplaceLabel),
      { target: { value: 'dep_new_value_2222' } },
    );
    fireEvent.click(
      within(dialog).getByRole('button', {
        name: enMessages.secrets.updateSubmit,
      }),
    );

    await waitFor(() => {
      expect(onSaved).toHaveBeenCalledWith(updatedBotSecret);
    });
    expect(fetchCalls[0]).toEqual({
      url: '/api/workspaces/ws-1/bots/bot-42/secrets/sec-bot-1',
      method: 'PUT',
      body: JSON.stringify({
        name: 'DEPLOY_TOKEN',
        domainMatch: 'api.github.com',
        matchSubdomains: false,
        pathPrefix: '',
        authScheme: 'bearer',
        value: 'dep_new_value_2222',
      }),
    });
  });

  it('omits value from PUT when input is empty or whitespace-only', async () => {
    const fetchCalls: Array<{ body: string }> = [];
    vi.stubGlobal(
      'fetch',
      vi.fn((_input: RequestInfo | URL, init?: RequestInit) => {
        fetchCalls.push({
          body: typeof init?.body === 'string' ? init.body : '',
        });
        return Promise.resolve(
          jsonResponse(makeSecret({ pathPrefix: '/v3' }), 200),
        );
      }),
    );

    const onClose = vi.fn();
    renderModal(makeSecret(), { onClose });

    const dialog = screen.getByRole('dialog');
    fireEvent.change(
      within(dialog).getByLabelText(enMessages.secrets.valueReplaceLabel),
      { target: { value: '   ' } },
    );
    fireEvent.change(
      within(dialog).getByLabelText(enMessages.secrets.pathPrefixLabel),
      { target: { value: '/v3' } },
    );
    fireEvent.click(
      within(dialog).getByRole('button', {
        name: enMessages.secrets.updateSubmit,
      }),
    );

    await waitFor(() => {
      expect(onClose).toHaveBeenCalledTimes(1);
    });
    const parsed = JSON.parse(fetchCalls[0]?.body ?? '{}') as Record<
      string,
      unknown
    >;
    expect(parsed).not.toHaveProperty('value');
    expect(parsed.pathPrefix).toBe('/v3');
  });

  it.each(['workspace', 'bot'] as const)(
    'renders multiline textarea for llm-google-cloud in %s scope',
    async (scope) => {
      const secret = makeSecret({
        id: 'sec-gc',
        scope,
        botId: scope === 'bot' ? 'bot-7' : null,
        name: 'llm-google-cloud',
        domainMatch: 'aiplatform.googleapis.com',
        maskedPreview: 'old@proj.iam.gserviceaccount.com',
      });
      const prettySA = JSON.stringify(
        {
          type: 'service_account',
          private_key_id: 'key-2',
          private_key:
            '-----BEGIN PRIVATE KEY-----\nxyz\n-----END PRIVATE KEY-----\n',
          client_email: 'new@proj.iam.gserviceaccount.com',
        },
        null,
        2,
      );
      const bodies: Array<Record<string, unknown>> = [];

      vi.stubGlobal(
        'fetch',
        vi.fn((_input: RequestInfo | URL, init?: RequestInit) => {
          bodies.push(
            JSON.parse(
              typeof init?.body === 'string' ? init.body : '{}',
            ) as Record<string, unknown>,
          );
          return Promise.resolve(
            jsonResponse(
              { ...secret, maskedPreview: 'new@proj.iam.gserviceaccount.com' },
              200,
            ),
          );
        }),
      );

      const onClose = vi.fn();
      renderModal(secret, {
        botId: scope === 'bot' ? 'bot-7' : undefined,
        onClose,
      });

      const dialog = screen.getByRole('dialog');
      const textarea = within(dialog).getByLabelText(
        enMessages.secrets.valueReplaceLabel,
      );
      expect(textarea.tagName).toBe('TEXTAREA');

      fireEvent.change(textarea, { target: { value: prettySA } });
      fireEvent.click(
        within(dialog).getByRole('button', {
          name: enMessages.secrets.updateSubmit,
        }),
      );

      await waitFor(() => {
        expect(onClose).toHaveBeenCalledTimes(1);
      });
      expect(bodies[0]?.value).toBe(prettySA);
    },
  );

  it('discards typed value on Cancel and Escape and reopens empty', () => {
    function Harness() {
      const [active, setActive] = useState<SecretMetadata | null>(makeSecret());
      return (
        <NextIntlClientProvider locale="en" messages={enMessages}>
          <button type="button" onClick={() => setActive(makeSecret())}>
            Reopen
          </button>
          <SecretEditModal
            secret={active}
            workspaceId="ws-1"
            onClose={() => setActive(null)}
            onSaved={vi.fn()}
          />
        </NextIntlClientProvider>
      );
    }

    render(<Harness />);

    const dialog = screen.getByRole('dialog');
    const input = within(dialog).getByLabelText<HTMLInputElement>(
      enMessages.secrets.valueReplaceLabel,
    );
    fireEvent.click(
      within(dialog).getByRole('button', {
        name: enMessages.secrets.showSecretValue,
      }),
    );
    fireEvent.change(input, { target: { value: 'unsaved-secret-123' } });

    fireEvent.click(
      within(dialog).getByRole('button', { name: enMessages.actions.cancel }),
    );
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Reopen' }));
    const reopened = screen.getByRole('dialog');
    const reopenedInput = within(reopened).getByLabelText<HTMLInputElement>(
      enMessages.secrets.valueReplaceLabel,
    );
    expect(reopenedInput.value).toBe('');
    expect(reopenedInput.type).toBe('password');

    fireEvent.change(reopenedInput, {
      target: { value: 'unsaved-secret-456' },
    });
    fireEvent(
      reopened,
      new Event('cancel', { bubbles: false, cancelable: true }),
    );
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Reopen' }));
    expect(
      within(screen.getByRole('dialog')).getByLabelText<HTMLInputElement>(
        enMessages.secrets.valueReplaceLabel,
      ).value,
    ).toBe('');
  });

  it.each([
    [400, 'validation_error', enMessages.errors.validationError],
    [403, 'auth.forbidden', enMessages.errors.authForbidden],
    [404, 'secret.not_found', enMessages.errors.secretNotFound],
    [409, 'secret.already_exists', enMessages.errors.secretAlreadyExists],
  ])(
    'displays translated alert and resets reveal on HTTP %i (%s)',
    async (status, code, expectedMessage) => {
      vi.stubGlobal(
        'fetch',
        vi.fn(() =>
          Promise.resolve(
            jsonResponse({ error: { code, message: 'failed' } }, status),
          ),
        ),
      );

      const onClose = vi.fn();
      renderModal(makeSecret(), { onClose });

      const dialog = screen.getByRole('dialog');
      const valueInput = within(dialog).getByLabelText<HTMLInputElement>(
        enMessages.secrets.valueReplaceLabel,
      );
      fireEvent.click(
        within(dialog).getByRole('button', {
          name: enMessages.secrets.showSecretValue,
        }),
      );
      expect(valueInput.type).toBe('text');
      fireEvent.change(valueInput, { target: { value: 'bad-value' } });

      fireEvent.click(
        within(dialog).getByRole('button', {
          name: enMessages.secrets.updateSubmit,
        }),
      );

      expect(
        await within(dialog).findByText(expectedMessage),
      ).toBeInTheDocument();
      expect(onClose).not.toHaveBeenCalled();
      expect(valueInput.type).toBe('password');
    },
  );

  it('requires headerName for header scheme and username for basic scheme', () => {
    renderModal(makeSecret());

    const dialog = screen.getByRole('dialog');
    const schemeSelect = within(dialog).getByLabelText(
      enMessages.secrets.schemeLabel,
    );

    fireEvent.change(schemeSelect, { target: { value: 'header' } });
    expect(
      within(dialog).getByLabelText(enMessages.secrets.headerNameLabel),
    ).toBeRequired();

    fireEvent.change(schemeSelect, { target: { value: 'basic' } });
    expect(
      within(dialog).getByLabelText(enMessages.secrets.usernameLabel),
    ).toBeRequired();
  });
});
