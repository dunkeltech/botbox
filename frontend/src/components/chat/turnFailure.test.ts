// SPDX-License-Identifier: AGPL-3.0-only

import { expect, it } from 'vitest';
import { turnFailureKey } from './turnFailure';

it('uses public recovery copy for failures and never returns unknown dependency text', () => {
  expect(turnFailureKey('engine.provider_failed')).toBe('providerFailed');
  expect(turnFailureKey('engine.interrupted')).toBe('turnInterrupted');
  expect(turnFailureKey('engine.guardrail_blocked')).toBe('guardrailBlocked');
  expect(turnFailureKey('budget_exceeded')).toBe('budgetExceeded');
  expect(turnFailureKey('engine.usage_reconciliation_required')).toBe(
    'usageReconciliationRequired',
  );
  expect(turnFailureKey('secret_request.login_timeout')).toBe(
    'secretLoginTimeout',
  );
  for (const code of [
    '',
    'constructor',
    'private fixture credential from provider',
  ]) {
    expect(turnFailureKey(code)).toBe('turnFailed');
  }
});

it('maps an expired AI gateway token to its own recovery copy', () => {
  expect(turnFailureKey('engine.gateway_token_expired')).toBe(
    'gatewayTokenExpired',
  );
});
