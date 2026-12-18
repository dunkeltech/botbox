// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { ArrowDown, ArrowUp, Plus, X } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { type Dispatch, type SetStateAction, useState } from 'react';

import { Button, Card, Input, Select, Textarea } from '@/components/ui';

import type { Draft } from './BuildLineWizard';
import {
  type BuildLineGate,
  type BuildLineGateType,
  type BuildLineStep,
  GATE_TYPES,
  type GitProvider,
  MR_GATES,
  gateChecker,
  newGate,
  newStepKey,
} from './useBuilds';

const CHECKER_STYLE: Record<ReturnType<typeof gateChecker>, string> = {
  botbox: 'border-mint-line bg-mint-soft text-green-600',
  gitHost: 'border-mint-line bg-mint-soft text-green-600',
  ci: 'border-mint-line bg-mint-soft text-green-600',
  bot: 'border-blue-line bg-blue-tint text-blue',
  person: 'border-dark bg-dark text-paper',
};

const list = (value: string) =>
  value
    .split(',')
    .map((v) => v.trim())
    .filter(Boolean);

/** Steps of a build line and the quality gates between them. */
export function WizardSteps({
  draft,
  setDraft,
  provider,
}: {
  draft: Draft;
  setDraft: Dispatch<SetStateAction<Draft>>;
  provider: GitProvider;
}) {
  const t = useTranslations('builds.steps');
  const tGate = useTranslations('builds.gates');
  const [selected, setSelected] = useState(0);
  const index = Math.min(selected, draft.steps.length - 1);
  const step = draft.steps[index];
  const setStep = (patch: Partial<BuildLineStep>) =>
    setDraft((d) => ({
      ...d,
      steps: d.steps.map((s, i) => (i === index ? { ...s, ...patch } : s)),
    }));
  const setGate = (type: BuildLineGateType, patch: Partial<BuildLineGate>) =>
    step &&
    setStep({
      gates: step.gates.map((g) => (g.type === type ? { ...g, ...patch } : g)),
    });
  const roleName = (key?: string) =>
    draft.roles.find((r) => r.key === key)?.name ?? t('botbox');
  const available = GATE_TYPES.filter(
    (g) =>
      !step?.gates.some((x) => x.type === g) &&
      !(g === 'coverage' && provider !== 'gitlab'),
  );
  const roleBots =
    draft.roles.find((r) => r.key === step?.role)?.bots.length ?? 0;
  const judging = !!step?.gates.some(
    (g) => g.type === 'bot_review' || g.type === 'criteria_evidence',
  );
  // The lead splits for others; a review judges one change.
  const canSplit =
    step?.kind === 'bot' &&
    step.role !== draft.leadKey &&
    roleBots > 1 &&
    !judging;
  const earlierMR = draft.steps
    .slice(0, index + 1)
    .some((s) => s.gates.some((g) => g.type === 'merge_request_open'));

  function move(delta: number) {
    const target = index + delta;
    if (target < 0 || target >= draft.steps.length) return;
    setDraft((d) => {
      const steps = [...d.steps];
      const [moved] = steps.splice(index, 1);
      if (moved) steps.splice(target, 0, moved);
      return { ...d, steps };
    });
    setSelected(target);
  }

  return (
    <div className="flex flex-wrap items-start gap-5">
      <Card className="min-w-0 flex-[1_1_260px] overflow-hidden p-0">
        <ol aria-label={t('listAria')}>
          {draft.steps.map((s, i) => (
            <li key={s.key}>
              <button
                type="button"
                aria-pressed={i === index}
                onClick={() => setSelected(i)}
                className={`flex w-full gap-3 border-b border-line px-4 py-3.5 text-left focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-[-2px] focus-visible:outline-green ${i === index ? 'bg-mint-soft' : 'bg-paper hover:bg-paper-2'}`}
              >
                <span className="grid h-7 w-7 shrink-0 place-items-center rounded-xs bg-dark text-[14px] font-black text-paper">
                  {i + 1}
                </span>
                <span className="min-w-0">
                  <strong className="block">{s.name}</strong>
                  <span className="block text-[14px] text-ink-2">
                    {s.kind === 'merge'
                      ? t('mergeByBotbox')
                      : s.split
                        ? t('splitWho', { role: roleName(s.role) })
                        : roleName(s.role)}
                  </span>
                  <span className="block text-[13px] text-muted">
                    {t('gateCount', { count: s.gates.length })}
                  </span>
                </span>
              </button>
            </li>
          ))}
        </ol>
        <div className="p-3">
          <Button
            variant="secondary"
            className="w-full"
            disabled={draft.steps.length >= 12}
            onClick={() => {
              const key = newStepKey(draft.steps.map((s) => s.key));
              const insertAt =
                draft.steps.at(-1)?.kind === 'merge'
                  ? draft.steps.length - 1
                  : draft.steps.length;
              setDraft((d) => {
                const steps = [...d.steps];
                steps.splice(insertAt, 0, {
                  key,
                  name: t('newStep'),
                  kind: 'bot',
                  role: d.roles[0]?.key ?? '',
                  instructions: t('newInstructions'),
                  gates: [],
                  onFail: key,
                  maxAttempts: 3,
                });
                return { ...d, steps };
              });
              setSelected(insertAt);
            }}
          >
            <Plus className="h-4 w-4" aria-hidden="true" />
            {t('add')}
          </Button>
        </div>
      </Card>
      {step ? (
        <Card className="flex min-w-0 flex-[999_1_420px] flex-col gap-5 p-6">
          <div className="flex flex-wrap items-end gap-2.5">
            <div className="min-w-0 flex-[1_1_220px]">
              <Input
                label={t('name')}
                value={step.name}
                maxLength={80}
                onChange={(e) => setStep({ name: e.target.value })}
              />
            </div>
            <Button
              variant="icon"
              aria-label={t('upAria')}
              disabled={index === 0}
              onClick={() => move(-1)}
            >
              <ArrowUp className="h-4 w-4" aria-hidden="true" />
            </Button>
            <Button
              variant="icon"
              aria-label={t('downAria')}
              disabled={index === draft.steps.length - 1}
              onClick={() => move(1)}
            >
              <ArrowDown className="h-4 w-4" aria-hidden="true" />
            </Button>
            <Button
              variant="icon"
              aria-label={t('removeAria', { name: step.name })}
              disabled={draft.steps.length <= 1}
              onClick={() => {
                setDraft((d) => ({
                  ...d,
                  steps: d.steps
                    .filter((_, i) => i !== index)
                    .map((s) =>
                      s.onFail === step.key ? { ...s, onFail: s.key } : s,
                    ),
                }));
                setSelected(Math.max(0, index - 1));
              }}
            >
              <X className="h-4 w-4" aria-hidden="true" />
            </Button>
          </div>
          <Select
            label={t('who')}
            value={step.kind === 'merge' ? '' : (step.role ?? '')}
            helperText={step.kind === 'merge' ? t('mergeHelp') : t('whoHelp')}
            onChange={(e) => {
              if (e.target.value === '') {
                const gates = step.gates.some(
                  (g) => g.type === 'human_approval',
                )
                  ? step.gates
                  : [...step.gates, newGate('human_approval')];
                setStep({
                  kind: 'merge',
                  role: undefined,
                  instructions: '',
                  gates,
                  onFail:
                    draft.steps.find((s) => s.kind === 'bot')?.key ?? step.key,
                });
              } else {
                setStep({
                  kind: 'bot',
                  role: e.target.value,
                  onFail: step.kind === 'merge' ? step.key : step.onFail,
                });
              }
            }}
          >
            {draft.roles.map((r) => (
              <option key={r.key} value={r.key}>
                {r.name}
              </option>
            ))}
            {index === draft.steps.length - 1 ? (
              <option value="">{t('botboxMerges')}</option>
            ) : null}
          </Select>
          {canSplit ? (
            <div className="flex items-center justify-between gap-4 rounded-md border border-line bg-paper-2 px-4 py-3.5">
              <span>
                <strong className="block text-[15px]">{t('split')}</strong>
                <span className="block text-[14px] leading-[1.45] text-muted">
                  {step.split
                    ? t('splitOn', {
                        count: Math.min(roleBots, 6),
                        role: roleName(step.role),
                      })
                    : t('splitOff', { role: roleName(step.role) })}
                </span>
              </span>
              <button
                type="button"
                role="switch"
                aria-checked={!!step.split}
                aria-label={t('split')}
                onClick={() => setStep({ split: !step.split })}
                className="grid h-11 w-[52px] shrink-0 place-items-center focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-green"
              >
                <span
                  className={`block h-[30px] w-[52px] rounded-pill p-[3px] ${step.split ? 'bg-green' : 'bg-on-dark-muted'}`}
                >
                  <span
                    className={`block h-6 w-6 rounded-full bg-paper transition-transform duration-150 ${step.split ? 'translate-x-[22px]' : ''}`}
                  />
                </span>
              </button>
            </div>
          ) : null}
          {step.kind === 'bot' ? (
            <Textarea
              label={t('instructions')}
              value={step.instructions}
              rows={4}
              maxLength={4000}
              onChange={(e) => setStep({ instructions: e.target.value })}
            />
          ) : null}
          <section
            aria-label={t('gates')}
            className="flex flex-col gap-3 border-t border-line pt-5"
          >
            <div>
              <h2 className="text-[22px] font-black">{t('gates')}</h2>
              <p className="text-[14px] text-muted">
                {index < draft.steps.length - 1
                  ? t('gatesLead', { next: draft.steps[index + 1]?.name ?? '' })
                  : t('gatesLeadLast')}
              </p>
            </div>
            <ul className="flex flex-col overflow-hidden rounded-md border border-line">
              {step.gates.length === 0 ? (
                <li className="bg-amber-tint p-3.5 text-[14px] text-amber">
                  {t('noGates')}
                </li>
              ) : null}
              {step.gates.map((g) => {
                const checker = gateChecker(g.type);
                const needsMR = MR_GATES.has(g.type) && !earlierMR;
                return (
                  <li
                    key={g.type}
                    className="flex flex-col gap-2 border-b border-line p-3.5 last:border-b-0"
                  >
                    <div className="flex items-start gap-3">
                      <span className="min-w-0 flex-1">
                        <strong className="block text-[15px] leading-[1.4]">
                          {tGate(`${g.type}.label`)}
                        </strong>
                        <span className="block text-[13px] text-muted">
                          {tGate(`${g.type}.detail`)}
                        </span>
                      </span>
                      <span
                        className={`inline-flex shrink-0 items-center rounded-pill border px-2.5 py-0.5 text-[13px] font-bold ${CHECKER_STYLE[checker]}`}
                      >
                        {t(`checker.${checker}`)}
                      </span>
                      <Button
                        variant="icon"
                        aria-label={t('removeGateAria', {
                          gate: tGate(`${g.type}.label`),
                        })}
                        onClick={() =>
                          setStep({
                            gates: step.gates.filter((x) => x.type !== g.type),
                          })
                        }
                      >
                        <X className="h-4 w-4" aria-hidden="true" />
                      </Button>
                    </div>
                    {g.type === 'ci_jobs' ? (
                      <Input
                        label={t('jobs')}
                        mono
                        value={(g.jobs ?? []).join(', ')}
                        helperText={t('listHelp')}
                        onChange={(e) =>
                          setGate(g.type, { jobs: list(e.target.value) })
                        }
                      />
                    ) : null}
                    {g.type === 'protected_paths' ? (
                      <Input
                        label={t('paths')}
                        mono
                        value={(g.paths ?? []).join(', ')}
                        helperText={t('pathsHelp')}
                        onChange={(e) =>
                          setGate(g.type, { paths: list(e.target.value) })
                        }
                      />
                    ) : null}
                    {g.type === 'coverage' ? (
                      <Input
                        label={t('minPercent')}
                        type="number"
                        min={1}
                        max={100}
                        value={g.minPercent ?? 80}
                        onChange={(e) =>
                          setGate(g.type, {
                            minPercent: Number(e.target.value),
                          })
                        }
                      />
                    ) : null}
                    {g.type === 'diff_size' ? (
                      <Input
                        label={t('maxLines')}
                        type="number"
                        min={1}
                        value={g.maxLines ?? 600}
                        onChange={(e) =>
                          setGate(g.type, { maxLines: Number(e.target.value) })
                        }
                      />
                    ) : null}
                    {needsMR ? (
                      <p className="text-[13px] text-amber">{t('needsMR')}</p>
                    ) : null}
                  </li>
                );
              })}
            </ul>
            {available.length > 0 ? (
              <Select
                label={t('addGate')}
                value=""
                onChange={(e) => {
                  const type = e.target.value as BuildLineGateType;
                  // A review cannot be split, so adding one ends the split.
                  if (type)
                    setStep({
                      gates: [...step.gates, newGate(type)],
                      ...(type === 'bot_review' || type === 'criteria_evidence'
                        ? { split: false }
                        : {}),
                    });
                }}
              >
                <option value="">{t('pickGate')}</option>
                {available.map((g) => (
                  <option key={g} value={g}>
                    {tGate(`${g}.label`)}
                  </option>
                ))}
              </Select>
            ) : null}
          </section>
          <section
            aria-label={t('onFailTitle')}
            className="flex flex-col gap-3"
          >
            <h3 className="text-[18px] font-black">{t('onFailTitle')}</h3>
            <div className="grid gap-4 sm:grid-cols-2">
              <Select
                label={t('backTo')}
                value={step.onFail}
                onChange={(e) => setStep({ onFail: e.target.value })}
              >
                {draft.steps
                  .slice(0, index + 1)
                  .filter((s) => s.kind === 'bot')
                  .map((s) => (
                    <option key={s.key} value={s.key}>
                      {s.name}
                    </option>
                  ))}
              </Select>
              <Input
                label={t('attempts')}
                type="number"
                min={1}
                max={10}
                value={step.maxAttempts}
                onChange={(e) =>
                  setStep({
                    maxAttempts: Math.max(
                      1,
                      Math.min(10, Number(e.target.value) || 1),
                    ),
                  })
                }
              />
            </div>
          </section>
        </Card>
      ) : null}
    </div>
  );
}
