// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { ArrowLeft, Check, Dices } from 'lucide-react';
import Link from 'next/link';
import { useRouter } from 'next/navigation';
import { type FormEvent, useState } from 'react';
import { useTranslations } from 'next-intl';
import { useQuery, useQueryClient } from '@tanstack/react-query';

import { MissingModelPriceNotice } from '@/components/bots/MissingModelPriceNotice';
import {
  AskBeforeEditor,
  type AskBeforeRule,
} from '@/components/team/AskBeforeEditor';
import {
  Alert,
  BotAvatar,
  Button,
  Card,
  Eyebrow,
  Input,
  RadioCardGroup,
  Select,
} from '@/components/ui';
import {
  BotRoleField,
  roleDraftFromBot,
  roleRequestFields,
} from '@/components/roles/BotRoleField';
import { useAuth } from '@/context/AuthContext';
import {
  createBot,
  deleteBot,
  listLLMEndpointModels,
  listLLMEndpoints,
  listModelPrices,
  updateBot,
} from '@/lib/api-client';
import { generateRandomAvatarSeed } from '@/lib/avatar';
import { type ErrorTranslationKey, resolveErrorKey } from '@/lib/errors';
import { canCreateBot, canManageBot, canManageMembers } from '@/lib/rbac';
import type {
  AvatarMood,
  Bot,
  DriverType,
  LLMEndpoint,
  LlmEffort,
  SummaryEffort,
  WorkspaceSummary,
} from '@/types/api';

const MOOD_OPTIONS: AvatarMood[] = ['idle', 'thinking', 'action', 'offline'];
const AGENTS = [
  'anthropic',
  'openai',
  'google',
  'google-acp',
  'google-cloud',
  'openrouter',
  'openai-compatible',
] as const;
const AGENT_ALIASES: Record<string, string> = {
  claude: 'anthropic',
  codex: 'openai',
  agy: 'google',
};
const GOOGLE_CLOUD_PROJECT_RE = /^[a-z][a-z0-9-]{4,28}[a-z0-9]$/;
const OPENAI_COMPATIBLE = 'openai-compatible';

/**
 * Whether endpoint serves the protocol that provider's CLI speaks, so the bot
 * can route through it as an AI gateway (ADR-0064). Other agents never do.
 */
function gatewayServes(endpoint: LLMEndpoint, provider: string): boolean {
  switch (provider) {
    case 'anthropic':
      return !!endpoint.anthropicBaseUrl;
    case 'openai':
      return endpoint.openaiResponses;
    case 'google':
      return !!endpoint.geminiBaseUrl;
    default:
      return false;
  }
}
const GATEWAY_AGENTS = new Set(['anthropic', 'openai', 'google']);
const MIN_CONTEXT_WINDOW = 2048;
const MAX_CONTEXT_WINDOW = 2000000;
const STANDARD_LANGUAGES = ['en', 'de', 'fr'] as const;
const EFFORTS: LlmEffort[] = [
  'default',
  'low',
  'medium',
  'high',
  'xhigh',
  'max',
];
const SUMMARY_EFFORTS: SummaryEffort[] = ['default', 'low', 'medium', 'high'];

const DEFAULT_TURN_TIMEOUT_MINUTES = 10;

export interface BotBuilderFormProps {
  mode: 'create' | 'edit';
  workspace: WorkspaceSummary;
  bot?: Bot;
  /** Omit standalone page header & preview aside when embedded inside BotSettingsShell. */
  embedded?: boolean;
}

/**
 * Shared form for creating or configuring a workspace bot with live deterministic avatar preview
 * and RBAC-enforced edit/delete controls.
 */
export function BotBuilderForm({
  mode,
  workspace,
  bot,
  embedded = false,
}: BotBuilderFormProps) {
  const t = useTranslations('builder');
  const tActions = useTranslations('actions');
  const tErrors = useTranslations('errors');

  const router = useRouter();
  const queryClient = useQueryClient();
  const { user } = useAuth();

  const canEdit =
    mode === 'create'
      ? canCreateBot(workspace.role)
      : canManageBot(workspace.role, user?.id, bot);

  const [name, setName] = useState(bot?.name ?? '');
  const [role, setRole] = useState(() => roleDraftFromBot(bot));
  const [roleLinked, setRoleLinked] = useState(!!bot?.roleTemplateId);
  const [avatarSeed, setAvatarSeed] = useState(bot?.avatarSeed ?? 'atlas-005a');
  const [previewMood, setPreviewMood] = useState<AvatarMood>(
    bot?.mood ?? 'idle',
  );
  const [savedModel, setSavedModel] = useState({
    provider: bot
      ? (AGENT_ALIASES[bot.llmProvider] ?? bot.llmProvider)
      : 'anthropic',
    model: bot?.llmModel ?? '',
  });
  const [llmProvider, setLlmProvider] = useState(savedModel.provider);
  const [llmModel, setLlmModel] = useState(savedModel.model);
  const [savedEffort, setSavedEffort] = useState<LlmEffort>(
    bot?.llmEffort ?? 'default',
  );
  const [llmEffort, setLlmEffort] = useState(savedEffort);
  const [savedGoogleCloudProject, setSavedGoogleCloudProject] = useState(
    bot?.googleCloudProject ?? '',
  );
  const [googleCloudProject, setGoogleCloudProject] = useState(
    bot?.googleCloudProject ?? '',
  );
  const [savedEndpoint, setSavedEndpoint] = useState({
    endpointId: bot?.llmEndpointId ?? '',
    contextWindow: bot?.llmContextWindow ? String(bot.llmContextWindow) : '',
    imageInput: bot?.llmImageInput ?? false,
  });
  const [llmEndpointId, setLlmEndpointId] = useState(savedEndpoint.endpointId);
  const [contextWindow, setContextWindow] = useState(
    savedEndpoint.contextWindow,
  );
  const [imageInput, setImageInput] = useState(savedEndpoint.imageInput);
  const [driverType, setDriverType] = useState<DriverType>(
    bot?.driverType ?? workspace.defaultDriver,
  );
  const [replyLanguage, setReplyLanguage] = useState(
    bot?.replyLanguage ?? 'en',
  );
  const [turnTimeoutMinutes, setTurnTimeoutMinutes] = useState(
    String(bot?.turnTimeoutMinutes ?? DEFAULT_TURN_TIMEOUT_MINUTES),
  );
  const [askBefore, setAskBefore] = useState<AskBeforeRule[]>(
    bot?.askBefore ?? [],
  );
  const [savedSummary, setSavedSummary] = useState({
    model: bot?.summaryModel ?? '',
    effort: bot?.summaryEffort ?? 'default',
  });
  const [summaryModel, setSummaryModel] = useState(savedSummary.model);
  const [summaryEffort, setSummaryEffort] = useState<SummaryEffort>(
    savedSummary.effort,
  );

  const [submitting, setSubmitting] = useState(false);
  const [errorKey, setErrorKey] = useState<ErrorTranslationKey | null>(null);
  const [savedBanner, setSavedBanner] = useState(false);
  const [missingModelPrice, setMissingModelPrice] = useState(
    bot?.missingModelPrice,
  );
  const [confirmingDelete, setConfirmingDelete] = useState(false);
  const [deleting, setDeleting] = useState(false);

  const priceQuery = useQuery({
    queryKey: ['bot-builder-model-prices', workspace.id],
    queryFn: () => listModelPrices(workspace.id),
    enabled: canEdit,
    retry: false,
  });
  const nativeACP = llmProvider === 'google-acp';
  const googleCloud = llmProvider === 'google-cloud';
  const endpointBot = llmProvider === OPENAI_COMPATIBLE;
  const gatewayAgent = GATEWAY_AGENTS.has(llmProvider);
  const gatewayBound = gatewayAgent && llmEndpointId !== '';
  // Pi needs an endpoint; a gateway-bound agent picks models from its gateway.
  const usesEndpointModels = endpointBot || gatewayBound;
  const endpointsQuery = useQuery({
    queryKey: ['bot-builder-llm-endpoints', workspace.id],
    queryFn: () => listLLMEndpoints(workspace.id),
    enabled: canEdit && (endpointBot || gatewayAgent),
    retry: false,
  });
  const endpointModelsQuery = useQuery({
    queryKey: ['bot-builder-llm-endpoint-models', workspace.id, llmEndpointId],
    queryFn: () => listLLMEndpointModels(workspace.id, llmEndpointId),
    enabled: canEdit && usesEndpointModels && llmEndpointId !== '',
    retry: false,
  });
  const priceProvider = nativeACP || googleCloud ? 'google' : llmProvider;
  const pricedModels = (priceQuery.data?.prices ?? [])
    .filter(
      (price) =>
        price.provider === priceProvider && price.model === price.model.trim(),
    )
    .map((price) => price.model)
    .sort((a, b) => a.localeCompare(b));
  // Endpoint bots may only save priced models, but the endpoint's own list
  // shows which models still need a price.
  const endpointModels = usesEndpointModels
    ? Array.from(
        new Set([...(endpointModelsQuery.data?.models ?? []), ...pricedModels]),
      ).sort((a, b) => a.localeCompare(b))
    : [];
  const endpointModelsUnpriced = endpointModels.filter(
    (model) => !pricedModels.includes(model),
  );
  const endpointList = endpointsQuery.data?.endpoints ?? [];
  const gatewayList = endpointList.filter((endpoint) =>
    gatewayServes(endpoint, llmProvider),
  );
  // Keep a saved binding selectable even if the list has not loaded yet.
  const showGatewaySelect =
    gatewayAgent && (gatewayList.length > 0 || llmEndpointId !== '');
  const trimmedContextWindow = contextWindow.trim();
  const contextWindowValid =
    !endpointBot ||
    trimmedContextWindow === '' ||
    (/^\d+$/.test(trimmedContextWindow) &&
      Number(trimmedContextWindow) >= MIN_CONTEXT_WINDOW &&
      Number(trimmedContextWindow) <= MAX_CONTEXT_WINDOW);
  const endpointSettingsChanged =
    (endpointBot &&
      (llmEndpointId !== savedEndpoint.endpointId ||
        trimmedContextWindow !== savedEndpoint.contextWindow ||
        imageInput !== savedEndpoint.imageInput)) ||
    (gatewayAgent && llmEndpointId !== savedEndpoint.endpointId);
  const keepsSavedModel =
    mode === 'edit' &&
    llmProvider === savedModel.provider &&
    llmModel === savedModel.model;
  const trimmedGoogleCloudProject = googleCloudProject.trim();
  const googleCloudProjectValid =
    !googleCloud || GOOGLE_CLOUD_PROJECT_RE.test(trimmedGoogleCloudProject);
  const googleCloudProjectWarning =
    googleCloud && trimmedGoogleCloudProject !== '' && !googleCloudProjectValid
      ? t('googleCloudProjectInvalid')
      : undefined;
  const modelIsPriced = pricedModels.includes(llmModel);
  const canSaveModel =
    googleCloudProjectValid &&
    contextWindowValid &&
    (!endpointBot || llmEndpointId !== '') &&
    (keepsSavedModel || (nativeACP ? !!llmModel.trim() : modelIsPriced));
  const hasNoPricedModels =
    !nativeACP &&
    !endpointBot &&
    canEdit &&
    priceQuery.isSuccess &&
    pricedModels.length === 0;
  const modelHelp = !canEdit
    ? undefined
    : priceQuery.isPending
      ? t('modelPricesLoading')
      : priceQuery.isError
        ? t('modelPricesError')
        : hasNoPricedModels
          ? t('modelPricesEmpty')
          : undefined;
  const endpointModelHelp = !canEdit
    ? undefined
    : endpointModelsQuery.isFetching
      ? t('endpointModelsLoading')
      : endpointModelsQuery.isError
        ? t('endpointModelsError')
        : endpointModelsUnpriced.length > 0
          ? gatewayBound
            ? t('gatewayModelNeedsPrice', { provider: priceProvider })
            : t('endpointModelNeedsPrice')
          : modelHelp;
  // agy over ACP has no effort setting, and endpoints do not advertise
  // reasoning support (ADR-0062, ADR-0072).
  const effortAvailable = !endpointBot && !nativeACP;
  // Summary models come from the same priced list as the bot's own model,
  // because the bot's CLI runs the summary with the bot's credential.
  const summaryModels = usesEndpointModels
    ? endpointModels.filter((model) => pricedModels.includes(model))
    : pricedModels;
  const keepsSavedSummary =
    llmProvider === savedModel.provider &&
    summaryModel !== '' &&
    summaryModel === savedSummary.model;
  const trimmedSummaryModel = summaryModel.trim();
  const effortFields = {
    llmEffort: effortAvailable ? llmEffort : ('default' as LlmEffort),
  };
  const summaryFields = {
    summaryModel: trimmedSummaryModel,
    summaryEffort:
      trimmedSummaryModel !== '' && effortAvailable
        ? summaryEffort
        : ('default' as SummaryEffort),
  };
  const endpointFields = endpointBot
    ? {
        llmEndpointId,
        llmImageInput: imageInput,
        ...(trimmedContextWindow !== ''
          ? { llmContextWindow: Number(trimmedContextWindow) }
          : {}),
      }
    : gatewayBound
      ? { llmEndpointId }
      : {};
  // Only an update can drop a saved gateway; a new bot simply has none.
  const clearGateway =
    gatewayAgent && llmEndpointId === '' && savedEndpoint.endpointId !== ''
      ? { clearLlmEndpoint: true }
      : {};

  const hasCustomLanguage = !STANDARD_LANGUAGES.includes(
    replyLanguage as (typeof STANDARD_LANGUAGES)[number],
  );

  // The templates list which bots use them, so a saved bot makes them old.
  function refreshRoleTemplates() {
    void queryClient.invalidateQueries({
      queryKey: ['role-templates', workspace.id],
    });
  }

  async function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (!canEdit || !canSaveModel) {
      return;
    }
    setErrorKey(null);
    setSavedBanner(false);
    setSubmitting(true);

    try {
      if (mode === 'create') {
        const created = await createBot(workspace.id, {
          name: name.trim(),
          ...roleRequestFields(role, false),
          avatarSeed: avatarSeed.trim(),
          llmMode: 'cli',
          llmProvider,
          llmModel: llmModel.trim(),
          ...(googleCloud
            ? { googleCloudProject: trimmedGoogleCloudProject }
            : {}),
          ...endpointFields,
          ...effortFields,
          ...summaryFields,
          driverType,
          replyLanguage,
          turnTimeoutMinutes: Number(turnTimeoutMinutes),
          askBefore,
        });
        refreshRoleTemplates();
        router.push(`/bots/${created.id}`);
      } else if (bot) {
        const brainChanged =
          !keepsSavedModel ||
          endpointSettingsChanged ||
          (googleCloud &&
            trimmedGoogleCloudProject !== savedGoogleCloudProject);
        const updated = await updateBot(workspace.id, bot.id, {
          name: name.trim(),
          ...roleRequestFields(role, roleLinked),
          avatarSeed: avatarSeed.trim(),
          llmMode: 'cli',
          ...(brainChanged
            ? {
                llmProvider,
                llmModel: llmModel.trim(),
                ...(googleCloud
                  ? { googleCloudProject: trimmedGoogleCloudProject }
                  : {}),
                ...endpointFields,
                ...clearGateway,
              }
            : {}),
          ...effortFields,
          ...summaryFields,
          driverType,
          replyLanguage,
          turnTimeoutMinutes: Number(turnTimeoutMinutes),
          askBefore,
        });
        setName(updated.name);
        refreshRoleTemplates();
        setRole(roleDraftFromBot(updated));
        setRoleLinked(!!updated.roleTemplateId);
        setAvatarSeed(updated.avatarSeed);
        setTurnTimeoutMinutes(String(updated.turnTimeoutMinutes));
        setAskBefore(updated.askBefore ?? []);
        setSavedModel({
          provider: AGENT_ALIASES[updated.llmProvider] ?? updated.llmProvider,
          model: updated.llmModel,
        });
        setSavedGoogleCloudProject(updated.googleCloudProject ?? '');
        setGoogleCloudProject(updated.googleCloudProject ?? '');
        const nextEndpoint = {
          endpointId: updated.llmEndpointId ?? '',
          contextWindow: updated.llmContextWindow
            ? String(updated.llmContextWindow)
            : '',
          imageInput: updated.llmImageInput ?? false,
        };
        setSavedEndpoint(nextEndpoint);
        setLlmEndpointId(nextEndpoint.endpointId);
        setContextWindow(nextEndpoint.contextWindow);
        setImageInput(nextEndpoint.imageInput);
        const nextEffort = updated.llmEffort ?? 'default';
        setSavedEffort(nextEffort);
        setLlmEffort(nextEffort);
        const nextSummary = {
          model: updated.summaryModel ?? '',
          effort: updated.summaryEffort ?? 'default',
        };
        setSavedSummary(nextSummary);
        setSummaryModel(nextSummary.model);
        setSummaryEffort(nextSummary.effort);
        setMissingModelPrice(updated.missingModelPrice);
        setSavedBanner(true);
      }
    } catch (err) {
      setErrorKey(resolveErrorKey(err));
    } finally {
      setSubmitting(false);
    }
  }

  async function handleDelete() {
    if (!bot || !canEdit) {
      return;
    }
    setErrorKey(null);
    setDeleting(true);
    try {
      await deleteBot(workspace.id, bot.id);
      router.push('/');
    } catch (err) {
      setErrorKey(resolveErrorKey(err));
      setDeleting(false);
    }
  }

  const effectiveSeed = avatarSeed.trim() || 'botbox-001a';

  const backHref = mode === 'edit' && bot ? `/bots/${bot.id}` : '/';
  const backLabel =
    mode === 'edit' && bot ? t('backToWorkspace') : t('backToFleet');

  const dangerZoneCard =
    mode === 'edit' && bot && canEdit ? (
      <Card className="flex flex-col gap-3 border-dashed border-amber-line bg-amber-tint/40 p-5">
        <h2 className="text-[18px] font-black text-ink">
          {t('deleteSectionTitle')}
        </h2>
        <p className="text-[14px] leading-[1.5] text-ink-2">
          {t('deleteSectionBody')}
        </p>
        <div className="flex flex-wrap gap-3 pt-1">
          {confirmingDelete ? (
            <>
              <Button
                variant="primary"
                type="button"
                disabled={deleting}
                onClick={() => void handleDelete()}
                className="bg-amber hover:bg-dark"
              >
                {deleting ? t('deleting') : t('deleteConfirm')}
              </Button>
              <Button
                variant="secondary"
                type="button"
                disabled={deleting}
                onClick={() => setConfirmingDelete(false)}
              >
                {tActions('cancel')}
              </Button>
            </>
          ) : (
            <Button
              variant="secondary"
              type="button"
              onClick={() => setConfirmingDelete(true)}
            >
              {t('deleteButton')}
            </Button>
          )}
        </div>
      </Card>
    ) : null;

  const formElement = (
    <form
      onSubmit={(event) => void handleSubmit(event)}
      className="flex flex-col gap-5"
    >
      <Card className="flex flex-col gap-5 p-6">
        <div className="flex items-center gap-3">
          <span className="grid h-7 w-7 shrink-0 place-items-center rounded-pill bg-dark text-[13px] font-black text-paper">
            {t('step1Num')}
          </span>
          <h2 className="text-[20px] font-black text-ink">
            {t('sectionIdentity')}
          </h2>
        </div>

        <div className="flex flex-col gap-4">
          <Input
            label={t('nameLabel')}
            placeholder={t('namePlaceholder')}
            value={name}
            disabled={!canEdit}
            required
            onChange={(event) => setName(event.target.value)}
          />
          <BotRoleField
            workspace={workspace}
            botId={bot?.id}
            botName={name}
            draft={role}
            onChange={setRole}
            disabled={!canEdit}
          />
        </div>

        <div className="flex flex-col gap-3">
          <span className="text-[14px] font-bold text-ink">
            {t('avatarCardTitle')}
          </span>
          <div className="flex flex-wrap items-center gap-5 rounded-md border border-line bg-paper-2 p-4">
            <BotAvatar
              seed={effectiveSeed}
              mood={previewMood}
              size={84}
              tile
              showStatusDot
            />
            <div className="flex min-w-[220px] flex-1 flex-col gap-3">
              <div className="flex flex-wrap items-end gap-2">
                <div className="min-w-[180px] flex-1">
                  <Input
                    label={t('avatarSeedLabel')}
                    helperText={t('avatarSeedHelper')}
                    mono
                    autoCorrect="off"
                    autoCapitalize="none"
                    spellCheck={false}
                    value={avatarSeed}
                    disabled={!canEdit}
                    required
                    onChange={(event) => setAvatarSeed(event.target.value)}
                  />
                </div>
                {canEdit ? (
                  <Button
                    variant="secondary"
                    type="button"
                    onClick={() =>
                      setAvatarSeed(generateRandomAvatarSeed(name || 'bot'))
                    }
                    className="mb-6"
                  >
                    <Dices className="h-4 w-4" aria-hidden="true" />
                    <span>{t('randomizeSeed')}</span>
                  </Button>
                ) : null}
              </div>
              <div className="flex flex-wrap items-center gap-1.5">
                <span className="mr-1 text-[12px] font-bold text-muted">
                  {t('moodPreviewLabel')}
                </span>
                {MOOD_OPTIONS.map((mood) => {
                  const active = previewMood === mood;
                  return (
                    <button
                      key={mood}
                      type="button"
                      aria-pressed={active}
                      onClick={() => setPreviewMood(mood)}
                      className={`min-h-[36px] rounded-pill border px-3 text-[12px] font-bold transition duration-150 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green ${
                        active
                          ? 'border-dark bg-dark text-paper'
                          : 'border-line bg-paper text-ink-2 hover:border-green-light'
                      }`}
                    >
                      {t(`moods.${mood}`)}
                    </button>
                  );
                })}
              </div>
            </div>
          </div>
        </div>
      </Card>

      <Card className="flex flex-col gap-5 p-6">
        <div className="flex items-center gap-3">
          <span className="grid h-7 w-7 shrink-0 place-items-center rounded-pill bg-dark text-[13px] font-black text-paper">
            {t('step2Num')}
          </span>
          <h2 className="text-[20px] font-black text-ink">
            {t('sectionBrain')}
          </h2>
        </div>

        <div className="grid gap-4 sm:grid-cols-2">
          <Select
            label={t('agentLabel')}
            value={llmProvider}
            disabled={!canEdit}
            onChange={(event) => {
              const selected = event.target.value;
              setLlmProvider(selected);
              setLlmModel(
                selected === savedModel.provider ? savedModel.model : '',
              );
              setGoogleCloudProject(
                selected === 'google-cloud' ? savedGoogleCloudProject : '',
              );
              const restoreEndpoint = selected === savedModel.provider;
              setLlmEndpointId(restoreEndpoint ? savedEndpoint.endpointId : '');
              setContextWindow(
                restoreEndpoint ? savedEndpoint.contextWindow : '',
              );
              setImageInput(restoreEndpoint && savedEndpoint.imageInput);
              // Each provider's models support other effort levels.
              setLlmEffort(restoreEndpoint ? savedEffort : 'default');
              // A summary model belongs to its provider.
              setSummaryModel(restoreEndpoint ? savedSummary.model : '');
              setSummaryEffort(
                restoreEndpoint ? savedSummary.effort : 'default',
              );
            }}
          >
            {AGENTS.map((provider) => (
              <option key={provider} value={provider}>
                {t(`agents.${provider}`)}
              </option>
            ))}
          </Select>

          {endpointBot ? (
            <Select
              label={t('endpointLabel')}
              helperText={
                endpointsQuery.isPending && canEdit
                  ? t('endpointsLoading')
                  : endpointsQuery.isError
                    ? t('endpointsError')
                    : endpointsQuery.isSuccess && endpointList.length === 0
                      ? t('endpointsEmpty')
                      : undefined
              }
              value={llmEndpointId}
              disabled={!canEdit || endpointList.length === 0}
              required
              onChange={(event) => {
                setLlmEndpointId(event.target.value);
                setLlmModel(
                  event.target.value === savedEndpoint.endpointId &&
                    llmProvider === savedModel.provider
                    ? savedModel.model
                    : '',
                );
              }}
            >
              <option value="" disabled>
                {t('chooseEndpoint')}
              </option>
              {endpointList.map((endpoint) => (
                <option key={endpoint.id} value={endpoint.id}>
                  {endpoint.name}
                </option>
              ))}
            </Select>
          ) : null}

          {showGatewaySelect ? (
            <Select
              label={t('gatewayLabel')}
              helperText={t('gatewayHelp')}
              value={llmEndpointId}
              disabled={!canEdit}
              onChange={(event) => {
                setLlmEndpointId(event.target.value);
                setLlmModel(
                  event.target.value === savedEndpoint.endpointId &&
                    llmProvider === savedModel.provider
                    ? savedModel.model
                    : '',
                );
              }}
            >
              <option value="">{t('gatewayDirect')}</option>
              {llmEndpointId !== '' &&
              !gatewayList.some((endpoint) => endpoint.id === llmEndpointId) ? (
                <option value={llmEndpointId} disabled>
                  {endpointList.find(
                    (endpoint) => endpoint.id === llmEndpointId,
                  )?.name ?? llmEndpointId}
                </option>
              ) : null}
              {gatewayList.map((endpoint) => (
                <option key={endpoint.id} value={endpoint.id}>
                  {endpoint.name}
                </option>
              ))}
            </Select>
          ) : null}

          {usesEndpointModels ? (
            <Select
              label={t('modelLabel')}
              helperText={endpointModelHelp}
              mono
              value={llmModel}
              disabled={
                !canEdit || llmEndpointId === '' || endpointModels.length === 0
              }
              required={!keepsSavedModel}
              onChange={(event) => setLlmModel(event.target.value)}
            >
              <option value="" disabled>
                {t('choosePricedModel')}
              </option>
              {keepsSavedModel &&
              llmModel &&
              !endpointModels.includes(llmModel) ? (
                <option value={llmModel} disabled>
                  {llmModel}
                </option>
              ) : null}
              {endpointModels.map((model) => {
                const priced = pricedModels.includes(model);
                return (
                  <option key={model} value={model} disabled={!priced}>
                    {priced ? model : t('endpointModelUnpriced', { model })}
                  </option>
                );
              })}
            </Select>
          ) : nativeACP ? (
            <Input
              label={t('modelLabel')}
              helperText={t('agyACPModelHelp')}
              mono
              value={llmModel}
              maxLength={100}
              disabled={!canEdit}
              required
              onChange={(event) => setLlmModel(event.target.value)}
            />
          ) : (
            <Select
              label={t('modelLabel')}
              helperText={modelHelp}
              mono
              value={llmModel}
              disabled={!canEdit || pricedModels.length === 0}
              required={!keepsSavedModel}
              onChange={(event) => setLlmModel(event.target.value)}
            >
              <option value="" disabled>
                {t('choosePricedModel')}
              </option>
              {keepsSavedModel && llmModel && !modelIsPriced ? (
                <option value={llmModel} disabled>
                  {llmModel}
                </option>
              ) : null}
              {pricedModels.map((model) => (
                <option key={model} value={model}>
                  {model}
                </option>
              ))}
            </Select>
          )}

          {effortAvailable ? (
            <Select
              label={t('effortLabel')}
              helperText={t('effortHelp')}
              value={llmEffort}
              disabled={!canEdit}
              onChange={(event) =>
                setLlmEffort(event.target.value as LlmEffort)
              }
            >
              {EFFORTS.map((effort) => (
                <option key={effort} value={effort}>
                  {t(`efforts.${effort}`)}
                </option>
              ))}
            </Select>
          ) : null}
        </div>
        {nativeACP ? (
          <div className="rounded-card border border-amber-line bg-amber-tint p-3 text-[14px] text-ink">
            <p>{t('agyACPLicenseNotice')}</p>
            <p className="mt-2">{t('agyACPSetupHelp')}</p>
            {bot ? (
              <code className="mt-2 block break-all">{`docker exec -it botbox-agy-acp-${bot.id} agy acp --login`}</code>
            ) : null}
          </div>
        ) : null}
        {googleCloud ? (
          <div className="flex flex-col gap-3">
            <Input
              label={t('googleCloudProjectLabel')}
              placeholder={t('googleCloudProjectPlaceholder')}
              helperText={t('googleCloudProjectHelp')}
              warning={googleCloudProjectWarning}
              mono
              autoCorrect="off"
              autoCapitalize="none"
              spellCheck={false}
              maxLength={30}
              value={googleCloudProject}
              disabled={!canEdit}
              required
              onChange={(event) => setGoogleCloudProject(event.target.value)}
            />
            <div className="rounded-card border border-mint-line bg-mint-soft p-3 text-[14px] text-ink">
              <p className="font-bold">{t('googleCloudBillingNotice')}</p>
              <p className="mt-1.5 text-ink-2">{t('googleCloudSetupHelp')}</p>
            </div>
          </div>
        ) : null}
        {hasNoPricedModels &&
        !missingModelPrice &&
        canManageMembers(workspace.role) ? (
          <Link
            href="/settings/budgets#model-prices"
            className="inline-flex min-h-[44px] w-fit items-center text-[14px] font-bold text-green-600 underline focus-visible:outline focus-visible:outline-2 focus-visible:outline-green"
          >
            {t('openModelPrices')}
          </Link>
        ) : null}
        {llmProvider === 'openrouter' && (
          <p className="text-sm text-ink">{t('openRouterHelp')}</p>
        )}
        {endpointBot ? (
          <div className="flex flex-col gap-3">
            <div className="grid gap-4 sm:grid-cols-2">
              <Input
                label={t('contextWindowLabel')}
                helperText={t('contextWindowHelp')}
                warning={
                  contextWindowValid ? undefined : t('contextWindowInvalid')
                }
                inputMode="numeric"
                placeholder="32768"
                mono
                value={contextWindow}
                disabled={!canEdit}
                onChange={(event) => setContextWindow(event.target.value)}
              />
              <div className="flex flex-col gap-1.5">
                <label className="flex min-h-[44px] items-center gap-3 rounded-sm border border-line p-3">
                  <input
                    type="checkbox"
                    className="h-5 w-5 accent-green-600 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
                    checked={imageInput}
                    disabled={!canEdit}
                    onChange={(event) => setImageInput(event.target.checked)}
                  />
                  <span className="font-bold text-ink">
                    {t('imageInputLabel')}
                  </span>
                </label>
                <p className="text-[14px] leading-[1.5] text-muted">
                  {t('imageInputHelp')}
                </p>
              </div>
            </div>
            <p className="text-sm text-ink">{t('openAICompatibleHelp')}</p>
            {canManageMembers(workspace.role) &&
            (endpointList.length === 0 || endpointModelsUnpriced.length > 0) ? (
              <div className="flex flex-wrap gap-4">
                {endpointsQuery.isSuccess && endpointList.length === 0 ? (
                  <Link
                    href="/settings/integrations#llm-endpoints"
                    className="inline-flex min-h-[44px] w-fit items-center text-[14px] font-bold text-green-600 underline focus-visible:outline focus-visible:outline-2 focus-visible:outline-green"
                  >
                    {t('openLLMEndpoints')}
                  </Link>
                ) : null}
                {endpointModelsUnpriced.length > 0 ? (
                  <Link
                    href="/settings/budgets#model-prices"
                    className="inline-flex min-h-[44px] w-fit items-center text-[14px] font-bold text-green-600 underline focus-visible:outline focus-visible:outline-2 focus-visible:outline-green"
                  >
                    {t('openModelPrices')}
                  </Link>
                ) : null}
              </div>
            ) : null}
          </div>
        ) : null}
        <div className="flex flex-col gap-3">
          <h3 className="text-[16px] font-black text-ink">
            {t('summaryHeading')}
          </h3>
          <div className="grid gap-4 sm:grid-cols-2">
            {nativeACP ? (
              <Input
                label={t('summaryModelLabel')}
                helperText={t('summaryModelHelp')}
                mono
                value={summaryModel}
                maxLength={100}
                disabled={!canEdit}
                onChange={(event) => setSummaryModel(event.target.value)}
              />
            ) : (
              <Select
                label={t('summaryModelLabel')}
                helperText={t('summaryModelHelp')}
                mono
                value={summaryModel}
                disabled={!canEdit}
                onChange={(event) => {
                  setSummaryModel(event.target.value);
                  if (event.target.value === '') {
                    setSummaryEffort('default');
                  }
                }}
              >
                <option value="">{t('summaryModelOff')}</option>
                {keepsSavedSummary && !summaryModels.includes(summaryModel) ? (
                  <option value={summaryModel} disabled>
                    {summaryModel}
                  </option>
                ) : null}
                {summaryModels.map((model) => (
                  <option key={model} value={model}>
                    {model}
                  </option>
                ))}
              </Select>
            )}
            {effortAvailable ? (
              <Select
                label={t('summaryEffortLabel')}
                helperText={t('summaryEffortHelp')}
                value={summaryEffort}
                disabled={!canEdit || summaryModel === ''}
                onChange={(event) =>
                  setSummaryEffort(event.target.value as SummaryEffort)
                }
              >
                {SUMMARY_EFFORTS.map((effort) => (
                  <option key={effort} value={effort}>
                    {t(`summaryEfforts.${effort}`)}
                  </option>
                ))}
              </Select>
            ) : null}
          </div>
        </div>
      </Card>

      <Card className="flex flex-col gap-5 p-6">
        <div className="flex items-center gap-3">
          <span className="grid h-7 w-7 shrink-0 place-items-center rounded-pill bg-dark text-[13px] font-black text-paper">
            {t('step3Num')}
          </span>
          <h2 className="text-[20px] font-black text-ink">
            {t('sectionComputer')}
          </h2>
        </div>

        <RadioCardGroup<DriverType>
          legend={t('driverLegend')}
          name="bot-driver-type"
          value={driverType}
          onChange={setDriverType}
          disabled={!canEdit}
          options={[
            { value: 'docker', title: t('driverDocker') },
            { value: 'kubernetes', title: t('driverK8s') },
          ]}
        />

        <Select
          label={t('replyLanguageLabel')}
          value={replyLanguage}
          disabled={!canEdit}
          onChange={(event) => setReplyLanguage(event.target.value)}
        >
          {STANDARD_LANGUAGES.map((lang) => (
            <option key={lang} value={lang}>
              {t(`languages.${lang}`)}
            </option>
          ))}
          {hasCustomLanguage ? (
            <option value={replyLanguage}>{replyLanguage}</option>
          ) : null}
        </Select>
        <Input
          label={t('turnTimeoutLabel')}
          helperText={t('turnTimeoutHelp')}
          type="number"
          min={1}
          max={120}
          step={1}
          value={turnTimeoutMinutes}
          disabled={!canEdit}
          required
          onChange={(event) => setTurnTimeoutMinutes(event.target.value)}
        />
        <div className="border-t border-line pt-4">
          <AskBeforeEditor
            value={askBefore}
            onChange={setAskBefore}
            allowRaiseBudget={false}
            canEdit={canEdit}
            disabled={submitting}
            hint={t('askBeforeHelp')}
          />
        </div>
      </Card>

      {canEdit ? (
        <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg bg-dark px-5 py-3.5 text-paper shadow-card">
          <p className="text-[13px] font-bold text-on-dark">
            {mode === 'create'
              ? t('stickySummaryCreate', { driver: driverType })
              : t('stickySummaryEdit', {
                  name: name || bot?.name || 'bot',
                  driver: driverType,
                })}
          </p>
          <div className="flex items-center gap-2.5">
            <Link
              href={backHref}
              className="inline-flex min-h-[44px] items-center rounded-sm border border-on-dark-faint/40 px-4 text-[14px] font-bold text-on-dark hover:text-paper focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green-light"
            >
              {tActions('cancel')}
            </Link>
            <Button type="submit" arrow disabled={submitting || !canSaveModel}>
              {submitting
                ? mode === 'create'
                  ? t('creating')
                  : t('saving')
                : mode === 'create'
                  ? t('createSubmit')
                  : t('saveSubmit')}
            </Button>
          </div>
        </div>
      ) : null}
    </form>
  );

  const banners = (
    <>
      {!canEdit ? <Alert tone="info">{tErrors('authForbidden')}</Alert> : null}
      {errorKey ? <Alert tone="warning">{tErrors(errorKey)}</Alert> : null}
      {savedBanner ? <Alert tone="success">{t('savedBanner')}</Alert> : null}
      {missingModelPrice ? (
        <MissingModelPriceNotice
          price={missingModelPrice}
          canManagePrices={canManageMembers(workspace.role)}
        />
      ) : null}
    </>
  );

  if (embedded) {
    return (
      <div className="flex flex-col gap-6">
        {banners}
        {formElement}
        {dangerZoneCard}
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-6">
      <div className="flex flex-col gap-3">
        <Link
          href={backHref}
          className="inline-flex min-h-[44px] w-fit items-center gap-2 rounded-sm px-2 text-[14px] font-bold text-green-600 transition duration-150 hover:bg-mint-soft focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
        >
          <ArrowLeft className="h-4 w-4" aria-hidden="true" />
          <span>{backLabel}</span>
        </Link>

        <Eyebrow>
          {mode === 'create' ? t('createEyebrow') : t('editEyebrow')}
        </Eyebrow>
        <h1 className="text-[34px] font-black leading-[1.15] tracking-[-0.01em] text-ink sm:text-[42px]">
          {mode === 'create'
            ? t('createTitle')
            : t('editTitle', { name: bot?.name ?? name })}
        </h1>
        <p className="max-w-2xl text-[16px] leading-[1.6] text-ink-2">
          {t('lead')}
        </p>

        {mode === 'edit' && bot ? (
          <nav
            aria-label={t('tabs.ariaLabel')}
            className="mt-1 flex flex-wrap gap-1 border-b border-line"
          >
            <Link
              href={`/bots/${bot.id}/settings`}
              aria-current="page"
              className="inline-flex min-h-[44px] items-center px-3.5 text-[14px] font-bold text-green-600 shadow-[inset_0_-2px_0_#3f9147] focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
            >
              {t('tabs.general')}
            </Link>
            <Link
              href={`/bots/${bot.id}/secrets`}
              className="inline-flex min-h-[44px] items-center px-3.5 text-[14px] font-bold text-ink-2 transition duration-150 hover:text-green-600 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
            >
              {t('tabs.secrets')}
            </Link>
          </nav>
        ) : null}
      </div>

      {banners}

      <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_320px] lg:items-start">
        {formElement}

        <aside className="flex flex-col gap-4 lg:sticky lg:top-6">
          <Card className="flex flex-col gap-4 p-5">
            <Eyebrow>{t('previewEyebrow')}</Eyebrow>
            <div className="flex items-center gap-3.5">
              <BotAvatar
                seed={effectiveSeed}
                mood={previewMood}
                size={60}
                tile
                decorative
              />
              <div className="min-w-0">
                <p className="truncate text-[18px] font-black text-ink">
                  {name.trim() || t('namePlaceholder')}
                </p>
                <p className="truncate font-mono text-[12px] text-muted">
                  {effectiveSeed}
                </p>
              </div>
            </div>
            <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1.5 border-t border-line pt-3 text-[13px]">
              <dt className="text-muted">{t('sectionBrain')}</dt>
              <dd className="truncate font-mono text-ink">
                {`${t(`agents.${llmProvider}`)} · ${llmModel}`}
              </dd>
              <dt className="text-muted">{t('sectionComputer')}</dt>
              <dd className="truncate font-mono text-ink">{driverType}</dd>
            </dl>
          </Card>

          <Card className="flex flex-col gap-3 p-5">
            <h3 className="text-[16px] font-black text-ink">
              {t('checklistTitle')}
            </h3>
            <ul className="flex flex-col gap-2.5 text-[13px] text-ink-2">
              <li className="flex items-start gap-2">
                <Check
                  className="mt-0.5 h-4 w-4 shrink-0 text-green-600"
                  aria-hidden="true"
                />
                <span>{t('checklistItem1')}</span>
              </li>
              <li className="flex items-start gap-2">
                <Check
                  className="mt-0.5 h-4 w-4 shrink-0 text-green-600"
                  aria-hidden="true"
                />
                <span>{t('checklistItem2')}</span>
              </li>
              <li className="flex items-start gap-2">
                <Check
                  className="mt-0.5 h-4 w-4 shrink-0 text-green-600"
                  aria-hidden="true"
                />
                <span>{t('checklistItem3')}</span>
              </li>
            </ul>
          </Card>

          {dangerZoneCard}
        </aside>
      </div>
    </div>
  );
}
