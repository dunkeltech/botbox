// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { SandboxAccessPanel } from '@/components/settings/SandboxAccessPanel';
import { WorkspaceSettingsShell } from '@/components/settings/WorkspaceSettingsShell';
import { useAuth } from '@/context/AuthContext';

function SandboxAccessContent() {
  const { activeWorkspace } = useAuth();
  if (!activeWorkspace) {
    return null;
  }

  return (
    <SandboxAccessPanel
      key={activeWorkspace.id}
      workspaceId={activeWorkspace.id}
      role={activeWorkspace.role}
    />
  );
}

/**
 * Workspace settings page for managing explicit one-way inter-sandbox HTTP grants.
 */
export default function SandboxAccessSettingsPage() {
  return (
    <WorkspaceSettingsShell>
      <SandboxAccessContent />
    </WorkspaceSettingsShell>
  );
}
