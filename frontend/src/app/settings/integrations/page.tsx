// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { GiteaInstancesPanel } from '@/components/settings/GiteaInstancesPanel';
import { GitLabInstancesPanel } from '@/components/settings/GitLabInstancesPanel';
import { LLMEndpointsPanel } from '@/components/settings/LLMEndpointsPanel';
import { MCPServersPanel } from '@/components/settings/MCPServersPanel';
import { WorkspaceSettingsShell } from '@/components/settings/WorkspaceSettingsShell';
import { useAuth } from '@/context/AuthContext';

function IntegrationsContent() {
  const { activeWorkspace } = useAuth();
  if (!activeWorkspace) {
    return null;
  }

  return (
    <div className="flex flex-col gap-6">
      <LLMEndpointsPanel
        key={`llm-${activeWorkspace.id}`}
        workspaceId={activeWorkspace.id}
        role={activeWorkspace.role}
        ignoreMissing
      />
      <MCPServersPanel
        key={`mcp-${activeWorkspace.id}`}
        workspaceId={activeWorkspace.id}
        role={activeWorkspace.role}
        ignoreMissing
      />
      <GitLabInstancesPanel
        key={activeWorkspace.id}
        workspaceId={activeWorkspace.id}
        role={activeWorkspace.role}
      />
      <GiteaInstancesPanel
        key={`gitea-${activeWorkspace.id}`}
        workspaceId={activeWorkspace.id}
        role={activeWorkspace.role}
      />
    </div>
  );
}

/**
 * Workspace LLM endpoints, MCP server registry, and self-hosted GitLab & Gitea origins settings page.
 */
export default function IntegrationsSettingsPage() {
  return (
    <WorkspaceSettingsShell>
      <IntegrationsContent />
    </WorkspaceSettingsShell>
  );
}
