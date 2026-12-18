// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { BuildLineWizard } from '@/components/builds/BuildLineWizard';
import { AppShell } from '@/components/shell/AppShell';
import { useAuth } from '@/context/AuthContext';

function NewLineContent() {
  const { activeWorkspace, user } = useAuth();
  if (!activeWorkspace || !user) return null;
  return (
    <BuildLineWizard
      key={activeWorkspace.id}
      workspaceId={activeWorkspace.id}
      role={activeWorkspace.role}
      userId={user.id}
    />
  );
}

/** Wizard for a new build line. */
export default function NewBuildLinePage() {
  return (
    <AppShell>
      <NewLineContent />
    </AppShell>
  );
}
