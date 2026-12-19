// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useRouter, useSearchParams } from 'next/navigation';
import { Suspense } from 'react';

import { RoleTemplatesPanel } from '@/components/roles/RoleTemplatesPanel';
import { WorkspaceSettingsShell } from '@/components/settings/WorkspaceSettingsShell';
import { useAuth } from '@/context/AuthContext';

function RoleTemplatesContent() {
  const { activeWorkspace } = useAuth();
  const router = useRouter();
  const templateId = useSearchParams().get('template');
  if (!activeWorkspace) return null;

  return (
    <RoleTemplatesPanel
      key={activeWorkspace.id}
      workspaceId={activeWorkspace.id}
      role={activeWorkspace.role}
      templateId={templateId}
      onSelect={(id) =>
        router.push(
          id
            ? `/settings/role-templates?template=${encodeURIComponent(id)}`
            : '/settings/role-templates',
          { scroll: false },
        )
      }
    />
  );
}

/**
 * Workspace settings route for role templates. The open template is part of the
 * URL, so the bot settings can link to it.
 */
export default function RoleTemplatesSettingsPage() {
  return (
    <WorkspaceSettingsShell>
      <Suspense fallback={null}>
        <RoleTemplatesContent />
      </Suspense>
    </WorkspaceSettingsShell>
  );
}
