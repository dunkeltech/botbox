// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { Eye, EyeOff, Lock, ShieldCheck } from 'lucide-react';
import { useTranslations } from 'next-intl';
import {
  type FormEvent,
  useCallback,
  useEffect,
  useId,
  useRef,
  useState,
} from 'react';

import {
  Alert,
  Button,
  Input,
  ModalDialog,
  Select,
  Textarea,
} from '@/components/ui';
import { updateBotSecret, updateWorkspaceSecret } from '@/lib/api-client';
import { type ErrorTranslationKey, resolveErrorKey } from '@/lib/errors';
import type {
  SecretAuthScheme,
  SecretMetadata,
  UpdateSecretRequest,
} from '@/types/api';

/** Props for the shared write-only secret edit and value-replacement modal. */
export interface SecretEditModalProps {
  secret: SecretMetadata | null;
  workspaceId: string;
  botId?: string;
  onClose: () => void;
  onSaved: (updated: SecretMetadata) => void | Promise<void>;
}

/**
 * Shared write-only edit modal for replacing a secret value and updating
 * destination/header metadata across workspace and bot secret views.
 */
export function SecretEditModal({
  secret,
  workspaceId,
  botId,
  onClose,
  onSaved,
}: SecretEditModalProps) {
  const tSecrets = useTranslations('secrets');
  const tActions = useTranslations('actions');
  const tErrors = useTranslations('errors');

  const valueInputId = useId();
  const subdomainsId = useId();
  const valueInputRef = useRef<HTMLInputElement | null>(null);

  const [secretName, setSecretName] = useState('');
  const [domainMatch, setDomainMatch] = useState('');
  const [matchSubdomains, setMatchSubdomains] = useState(false);
  const [pathPrefix, setPathPrefix] = useState('');
  const [authScheme, setAuthScheme] = useState<SecretAuthScheme>('bearer');
  const [headerName, setHeaderName] = useState('');
  const [username, setUsername] = useState('');
  const [secretValue, setSecretValue] = useState('');
  const [reveal, setReveal] = useState(false);
  const [saving, setSaving] = useState(false);
  const [errorKey, setErrorKey] = useState<ErrorTranslationKey | null>(null);

  const clearSensitiveValue = useCallback(() => {
    setSecretValue('');
    setReveal(false);
    if (valueInputRef.current) {
      valueInputRef.current.value = '';
    }
  }, []);

  useEffect(() => {
    if (!secret) {
      clearSensitiveValue();
      setErrorKey(null);
      setSaving(false);
      return;
    }

    setSecretName(secret.name);
    setDomainMatch(secret.domainMatch);
    setMatchSubdomains(secret.matchSubdomains);
    setPathPrefix(secret.pathPrefix);
    setAuthScheme(secret.authScheme);
    setHeaderName(secret.headerName);
    setUsername(secret.username);
    clearSensitiveValue();
    setErrorKey(null);
    setSaving(false);

    return () => {
      clearSensitiveValue();
    };
  }, [secret, clearSensitiveValue]);

  const handleClose = useCallback(() => {
    if (saving) {
      return;
    }
    clearSensitiveValue();
    setErrorKey(null);
    onClose();
  }, [saving, clearSensitiveValue, onClose]);

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!secret || saving) {
      return;
    }

    setSaving(true);
    setErrorKey(null);

    const payload: UpdateSecretRequest = {
      name: secretName.trim(),
      domainMatch: domainMatch.trim().toLowerCase(),
      matchSubdomains,
      pathPrefix: pathPrefix.trim(),
      authScheme,
      headerName: authScheme === 'header' ? headerName.trim() : undefined,
      username: authScheme === 'basic' ? username.trim() : undefined,
      value: secretValue.trim().length > 0 ? secretValue : undefined,
    };

    try {
      let updated: SecretMetadata;
      if (secret.scope === 'workspace') {
        updated = await updateWorkspaceSecret(workspaceId, secret.id, payload);
      } else {
        const targetBotId = botId ?? secret.botId ?? '';
        updated = await updateBotSecret(
          workspaceId,
          targetBotId,
          secret.id,
          payload,
        );
      }
      clearSensitiveValue();
      await onSaved(updated);
      onClose();
    } catch (err) {
      setReveal(false);
      setErrorKey(resolveErrorKey(err));
    } finally {
      setSaving(false);
    }
  }

  const isGoogleCloudSecret = secretName.trim() === 'llm-google-cloud';

  return (
    <ModalDialog
      open={secret !== null}
      onClose={handleClose}
      title={secret ? tSecrets('editFormTitle', { name: secret.name }) : ''}
      subtitle={tSecrets('editModalSubtitle')}
      closeLabel={tActions('close')}
    >
      {secret ? (
        <form
          onSubmit={(event) => void handleSubmit(event)}
          className="flex flex-col gap-4"
        >
          <div className="flex flex-wrap items-center justify-between gap-2 rounded-sm border border-line bg-paper-2 px-3.5 py-2.5 text-[13px]">
            <div className="flex flex-wrap items-center gap-2">
              <span
                className={`rounded-xs border px-2 py-0.5 text-[11px] font-bold ${
                  secret.scope === 'workspace'
                    ? 'border-blue-line bg-blue-tint text-blue'
                    : 'border-mint-line bg-mint-soft text-green-600'
                }`}
              >
                {secret.scope === 'workspace'
                  ? tSecrets('scopeWorkspaceBadge')
                  : tSecrets('scopeBotBadge')}
              </span>
              <span className="inline-flex items-center gap-1.5 font-mono text-[12px] text-ink">
                <Lock className="h-3.5 w-3.5 text-muted" aria-hidden="true" />
                <span className="font-sans text-muted">
                  {tSecrets('currentPreviewLabel')}:
                </span>
                <span>{secret.maskedPreview}</span>
              </span>
            </div>
            <ShieldCheck
              className="h-4 w-4 shrink-0 text-green-600"
              aria-hidden="true"
            />
          </div>

          {errorKey ? <Alert tone="warning">{tErrors(errorKey)}</Alert> : null}

          {isGoogleCloudSecret ? (
            <Textarea
              name="secretValue"
              rows={6}
              autoFocus
              autoComplete="off"
              autoCorrect="off"
              autoCapitalize="none"
              spellCheck={false}
              label={tSecrets('valueReplaceLabel')}
              helperText={tSecrets('googleCloudServiceAccountJsonHelp')}
              placeholder={tSecrets('googleCloudServiceAccountJsonPlaceholder')}
              mono
              value={secretValue}
              disabled={saving}
              onChange={(event) => setSecretValue(event.target.value)}
            />
          ) : (
            <div className="flex flex-col gap-1.5">
              <label
                htmlFor={valueInputId}
                className="text-[14px] font-bold text-ink"
              >
                {tSecrets('valueReplaceLabel')}
              </label>
              <div className="relative">
                <input
                  ref={valueInputRef}
                  id={valueInputId}
                  name="secretValue"
                  type={reveal ? 'text' : 'password'}
                  autoFocus
                  autoComplete="new-password"
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                  placeholder={tSecrets('valuePlaceholder')}
                  value={secretValue}
                  disabled={saving}
                  onChange={(event) => setSecretValue(event.target.value)}
                  className="min-h-[44px] w-full rounded-sm border-[1.5px] border-line-strong bg-paper py-2 pl-3.5 pr-12 font-mono text-[13px] text-ink transition duration-150 placeholder:text-muted focus:border-green-600 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green disabled:cursor-not-allowed disabled:bg-paper-2 disabled:text-ink-2"
                />
                <button
                  type="button"
                  aria-pressed={reveal}
                  aria-label={
                    reveal
                      ? tSecrets('hideSecretValue')
                      : tSecrets('showSecretValue')
                  }
                  disabled={saving}
                  onClick={() => setReveal((prev) => !prev)}
                  className="absolute right-0.5 top-1/2 inline-flex h-10 w-10 -translate-y-1/2 items-center justify-center rounded-xs text-ink-2 transition-colors hover:bg-mint-soft hover:text-green-600 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green disabled:cursor-not-allowed disabled:opacity-50"
                >
                  {reveal ? (
                    <EyeOff className="h-4 w-4" aria-hidden="true" />
                  ) : (
                    <Eye className="h-4 w-4" aria-hidden="true" />
                  )}
                </button>
              </div>
            </div>
          )}

          <div className="flex flex-col gap-4 border-t border-line pt-4">
            <h3 className="text-[14px] font-bold uppercase tracking-[0.04em] text-muted">
              {tSecrets('metadataSectionTitle')}
            </h3>

            <div className="grid gap-4 sm:grid-cols-2">
              <Input
                name="secretName"
                label={tSecrets('nameLabel')}
                placeholder={tSecrets('namePlaceholder')}
                mono
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
                value={secretName}
                disabled={saving}
                required
                onChange={(event) => setSecretName(event.target.value)}
              />
              <Input
                name="domainMatch"
                label={tSecrets('domainLabel')}
                placeholder={tSecrets('domainPlaceholder')}
                mono
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
                value={domainMatch}
                disabled={saving}
                required
                onChange={(event) => setDomainMatch(event.target.value)}
              />
            </div>

            <div className="grid gap-4 sm:grid-cols-2">
              <Input
                name="pathPrefix"
                label={tSecrets('pathPrefixLabel')}
                placeholder={tSecrets('pathPrefixPlaceholder')}
                mono
                autoCorrect="off"
                autoCapitalize="none"
                spellCheck={false}
                value={pathPrefix}
                disabled={saving}
                onChange={(event) => setPathPrefix(event.target.value)}
              />
              <div className="flex items-end">
                <div className="flex min-h-[44px] w-full items-center gap-3 rounded-sm border border-line bg-paper-2 px-3.5 py-2">
                  <input
                    id={subdomainsId}
                    name="matchSubdomains"
                    type="checkbox"
                    checked={matchSubdomains}
                    disabled={saving}
                    onChange={(event) =>
                      setMatchSubdomains(event.target.checked)
                    }
                    className="h-4 w-4 shrink-0 accent-green-600 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                  />
                  <label
                    htmlFor={subdomainsId}
                    className="cursor-pointer text-[14px] font-bold text-ink"
                  >
                    {tSecrets('subdomainsLabel')}
                  </label>
                </div>
              </div>
            </div>

            <div className="grid gap-4 sm:grid-cols-2">
              <Select
                name="authScheme"
                label={tSecrets('schemeLabel')}
                value={authScheme}
                disabled={saving}
                onChange={(event) =>
                  setAuthScheme(event.target.value as SecretAuthScheme)
                }
              >
                <option value="bearer">{tSecrets('schemeBearer')}</option>
                <option value="header">{tSecrets('schemeHeader')}</option>
                <option value="basic">{tSecrets('schemeBasic')}</option>
                <option value="token">{tSecrets('schemeToken')}</option>
              </Select>

              {authScheme === 'header' ? (
                <Input
                  name="headerName"
                  label={tSecrets('headerNameLabel')}
                  placeholder={tSecrets('headerNamePlaceholder')}
                  mono
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                  value={headerName}
                  disabled={saving}
                  required
                  onChange={(event) => setHeaderName(event.target.value)}
                />
              ) : null}

              {authScheme === 'basic' ? (
                <Input
                  name="username"
                  label={tSecrets('usernameLabel')}
                  placeholder={tSecrets('usernamePlaceholder')}
                  mono
                  autoCorrect="off"
                  autoCapitalize="none"
                  spellCheck={false}
                  value={username}
                  disabled={saving}
                  required
                  onChange={(event) => setUsername(event.target.value)}
                />
              ) : null}
            </div>
          </div>

          <div className="flex flex-wrap justify-end gap-2.5 border-t border-line pt-4">
            <Button
              type="button"
              variant="secondary"
              disabled={saving}
              onClick={handleClose}
            >
              {tActions('cancel')}
            </Button>
            <Button type="submit" arrow disabled={saving}>
              {saving ? tSecrets('savingSecret') : tSecrets('updateSubmit')}
            </Button>
          </div>
        </form>
      ) : null}
    </ModalDialog>
  );
}
