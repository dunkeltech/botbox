// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { BuildsView } from '@/components/builds/BuildsView';
import { AppShell } from '@/components/shell/AppShell';
import { useAuth } from '@/context/AuthContext';

function BuildsContent() {
  const { activeWorkspace, user } = useAuth();
  if (!activeWorkspace || !user) return null;
  return (
    <BuildsView
      key={activeWorkspace.id}
      workspaceId={activeWorkspace.id}
      role={activeWorkspace.role}
      userId={user.id}
    />
  );
}

/** Build lines and their runs (ADR-0070). */
export default function BuildsPage() {
  return (
    <AppShell>
      <BuildsContent />
    </AppShell>
  );
}
