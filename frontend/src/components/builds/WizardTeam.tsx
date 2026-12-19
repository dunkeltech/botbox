// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { Dices, Minus, Plus, X } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { type Dispatch, type SetStateAction } from 'react';

import { BotAvatar, Button, Card, Input, Select } from '@/components/ui';
import type { Bot, ModelPrice, WorkspaceMember } from '@/types/api';

import type { Draft, TeamRole } from './BuildLineWizard';
import { randomName, seedFor } from './useBuilds';

// These providers need settings that the wizard does not ask for, and ACP
// bots cannot report build results (ADR-0070).
const UNSUITED_PROVIDERS = new Set([
  'openai-compatible',
  'google-cloud',
  'google-acp',
]);

/** The team of a build line: roles with their bots, the lead and the people of the chat. */
export function WizardTeam({
  draft,
  setDraft,
  editing,
  userId,
  bots,
  members,
  prices,
  roleTemplates,
}: {
  draft: Draft;
  setDraft: Dispatch<SetStateAction<Draft>>;
  editing: boolean;
  userId: string;
  bots: Bot[];
  members: WorkspaceMember[];
  prices: ModelPrice[];
  roleTemplates: { id: string; name: string }[];
}) {
  const t = useTranslations('builds.team');
  const used = draft.roles.flatMap((r) => r.bots.map((b) => b.name));
  const taken = new Set(
    draft.roles.flatMap((r) => r.bots.map((b) => b.id).filter(Boolean)),
  );
  const free = bots.filter(
    (b) => !taken.has(b.id) && !UNSUITED_PROVIDERS.has(b.llmProvider),
  );
  const models = prices.filter((p) => !UNSUITED_PROVIDERS.has(p.provider));
  const setRole = (key: string, change: (role: TeamRole) => TeamRole) =>
    setDraft((d) => ({
      ...d,
      roles: d.roles.map((r) => (r.key === key ? change(r) : r)),
    }));
  const usedByStep = (key: string) => draft.steps.some((s) => s.role === key);

  function addRole() {
    setDraft((d) => {
      const names = d.roles.flatMap((r) => r.bots.map((b) => b.name));
      let n = d.roles.length + 1;
      while (d.roles.some((r) => r.key === `role-${n}`)) n++;
      const name = randomName(names);
      return {
        ...d,
        roles: [
          ...d.roles,
          {
            key: `role-${n}`,
            name: t('newRole'),
            roleTemplateId: '',
            bots: [{ name, seed: seedFor(name) }],
          },
        ],
      };
    });
  }

  return (
    <>
      {draft.roles.map((role) => (
        <Card
          key={role.key}
          className="flex flex-col gap-4 p-6"
          aria-label={role.name}
        >
          <div className="flex flex-wrap items-start gap-3">
            <div className="min-w-0 flex-[1_1_220px]">
              <Input
                label={t('roleName')}
                value={role.name}
                maxLength={80}
                onChange={(e) =>
                  setRole(role.key, (r) => ({ ...r, name: e.target.value }))
                }
              />
            </div>
            <div className="min-w-0 flex-[1_1_220px]">
              <Select
                label={t('roleTemplate')}
                value={role.roleTemplateId}
                helperText={t('roleTemplateHelp')}
                onChange={(e) =>
                  setRole(role.key, (r) => ({
                    ...r,
                    roleTemplateId: e.target.value,
                  }))
                }
              >
                <option value="">{t('noTemplate')}</option>
                {roleTemplates.map((tpl) => (
                  <option key={tpl.id} value={tpl.id}>
                    {tpl.name}
                  </option>
                ))}
              </Select>
            </div>
            <div
              role="group"
              aria-label={t('countAria', { role: role.name })}
              className="flex items-center gap-1 sm:mt-[26px]"
            >
              <Button
                variant="icon"
                aria-label={t('lessAria', { role: role.name })}
                disabled={role.bots.length <= 1}
                onClick={() =>
                  setRole(role.key, (r) => ({
                    ...r,
                    bots: r.bots.slice(0, -1),
                  }))
                }
              >
                <Minus className="h-4 w-4" aria-hidden="true" />
              </Button>
              <span className="min-w-[72px] text-center font-black">
                {t('botCount', { count: role.bots.length })}
              </span>
              <Button
                variant="icon"
                aria-label={t('moreAria', { role: role.name })}
                onClick={() => {
                  const name = randomName(used);
                  setRole(role.key, (r) => ({
                    ...r,
                    bots: [...r.bots, { name, seed: seedFor(name) }],
                  }));
                }}
              >
                <Plus className="h-4 w-4" aria-hidden="true" />
              </Button>
            </div>
          </div>
          <ul className="grid gap-3 [grid-template-columns:repeat(auto-fill,minmax(270px,1fr))]">
            {role.bots.map((bot, i) => (
              <li
                key={bot.seed}
                className="flex items-center gap-2.5 rounded-md border border-line bg-paper-2 p-2.5"
              >
                <BotAvatar seed={bot.seed} size={44} decorative />
                <div className="min-w-0 flex-1">
                  {bot.id ? (
                    <p className="font-bold">
                      {bot.name}
                      <span className="block text-[13px] font-normal text-muted">
                        {t('existing')}
                      </span>
                    </p>
                  ) : (
                    <Input
                      label={t('botName')}
                      value={bot.name}
                      maxLength={64}
                      onChange={(e) =>
                        setRole(role.key, (r) => ({
                          ...r,
                          bots: r.bots.map((b, j) =>
                            j === i ? { ...b, name: e.target.value } : b,
                          ),
                        }))
                      }
                    />
                  )}
                </div>
                {!bot.id ? (
                  <Button
                    variant="icon"
                    aria-label={t('rollAria', { name: bot.name })}
                    onClick={() => {
                      const name = randomName(used);
                      setRole(role.key, (r) => ({
                        ...r,
                        bots: r.bots.map((b, j) =>
                          j === i ? { name, seed: seedFor(name) } : b,
                        ),
                      }));
                    }}
                  >
                    <Dices className="h-4 w-4" aria-hidden="true" />
                  </Button>
                ) : null}
                <Button
                  variant="icon"
                  aria-label={t('removeAria', { name: bot.name })}
                  disabled={role.bots.length <= 1}
                  onClick={() =>
                    setRole(role.key, (r) => ({
                      ...r,
                      bots: r.bots.filter((_, j) => j !== i),
                    }))
                  }
                >
                  <X className="h-4 w-4" aria-hidden="true" />
                </Button>
              </li>
            ))}
          </ul>
          <div className="flex flex-wrap items-end gap-3">
            {free.length > 0 ? (
              <div className="min-w-0 flex-[1_1_260px]">
                <Select
                  label={t('addExisting')}
                  value=""
                  onChange={(e) => {
                    const bot = free.find((b) => b.id === e.target.value);
                    if (!bot) return;
                    setRole(role.key, (r) => ({
                      ...r,
                      bots: [
                        ...r.bots,
                        { id: bot.id, name: bot.name, seed: bot.avatarSeed },
                      ],
                    }));
                  }}
                >
                  <option value="">{t('pickBot')}</option>
                  {free.map((b) => (
                    <option key={b.id} value={b.id}>
                      {b.name}
                    </option>
                  ))}
                </Select>
              </div>
            ) : null}
            {draft.roles.length > 1 ? (
              <Button
                variant="secondary"
                disabled={usedByStep(role.key)}
                title={usedByStep(role.key) ? t('roleInUse') : undefined}
                onClick={() =>
                  setDraft((d) => ({
                    ...d,
                    roles: d.roles.filter((r) => r.key !== role.key),
                    leadKey:
                      d.leadKey === role.key
                        ? (d.roles.find((r) => r.key !== role.key)?.key ?? '')
                        : d.leadKey,
                  }))
                }
              >
                {t('removeRole')}
              </Button>
            ) : null}
          </div>
        </Card>
      ))}
      <div className="flex flex-wrap gap-2.5">
        <Button
          variant="secondary"
          disabled={draft.roles.length >= 10}
          onClick={addRole}
        >
          <Plus className="h-4 w-4" aria-hidden="true" />
          {t('addRole')}
        </Button>
        <Button
          variant="secondary"
          onClick={() =>
            setDraft((d) => {
              const names: string[] = [];
              return {
                ...d,
                roles: d.roles.map((r) => ({
                  ...r,
                  bots: r.bots.map((b) => {
                    if (b.id) return b;
                    const name = randomName(names);
                    names.push(name);
                    return { name, seed: seedFor(name) };
                  }),
                })),
              };
            })
          }
        >
          <Dices className="h-4 w-4" aria-hidden="true" />
          {t('rollAll')}
        </Button>
      </div>
      <Card className="flex flex-col gap-4 p-6">
        <div className="grid gap-5 sm:grid-cols-2">
          <Select
            label={t('lead')}
            value={draft.leadKey}
            helperText={t('leadHelp')}
            onChange={(e) =>
              setDraft((d) => ({ ...d, leadKey: e.target.value }))
            }
          >
            {draft.roles.map((r) => (
              <option key={r.key} value={r.key}>
                {r.name}
              </option>
            ))}
          </Select>
          <Select
            label={t('model')}
            mono
            value={draft.model}
            helperText={models.length === 0 ? t('modelNone') : t('modelHelp')}
            onChange={(e) => setDraft((d) => ({ ...d, model: e.target.value }))}
          >
            <option value="">{t('pickModel')}</option>
            {models.map((p) => (
              <option
                key={`${p.provider}|${p.model}`}
                value={`${p.provider}|${p.model}`}
              >
                {p.provider} · {p.model}
              </option>
            ))}
          </Select>
        </div>
      </Card>
      {!editing ? (
        <Card className="flex flex-col gap-4 p-6">
          <div>
            <h2 className="text-[22px] font-black">{t('people')}</h2>
            <p className="text-[14px] text-muted">{t('peopleHelp')}</p>
          </div>
          <fieldset className="grid gap-3 [grid-template-columns:repeat(auto-fill,minmax(260px,1fr))]">
            <legend className="sr-only">{t('people')}</legend>
            {members
              .filter((m) => m.userId !== userId)
              .map((m) => {
                const on = draft.people.includes(m.userId);
                return (
                  <label
                    key={m.userId}
                    className={`flex min-h-[44px] cursor-pointer items-center gap-3 rounded-md border-[1.5px] p-3 ${on ? 'border-green bg-mint-soft' : 'border-line bg-paper'}`}
                  >
                    <input
                      type="checkbox"
                      className="h-5 w-5 accent-green-600"
                      checked={on}
                      onChange={() =>
                        setDraft((d) => ({
                          ...d,
                          people: on
                            ? d.people.filter((p) => p !== m.userId)
                            : [...d.people, m.userId],
                        }))
                      }
                    />
                    <span className="leading-[1.4]">
                      <strong className="block text-[15px]">
                        {m.displayName}
                      </strong>
                      <span className="text-[13px] text-muted">
                        {m.roleDescription || m.role}
                      </span>
                    </span>
                  </label>
                );
              })}
          </fieldset>
          <p className="text-[13px] text-muted">{t('youJoin')}</p>
        </Card>
      ) : null}
    </>
  );
}
