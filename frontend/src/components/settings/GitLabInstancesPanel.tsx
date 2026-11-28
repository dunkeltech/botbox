// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import type { WorkspaceRole } from '@/types/api';
import { GitHostInstancesPanel } from './GitHostInstancesPanel';

/** Manages the current workspace's approved GitLab browser login, API, and Git HTTPS destinations. */
export function GitLabInstancesPanel({
  workspaceId,
  role,
}: {
  workspaceId: string;
  role: WorkspaceRole;
}) {
  return (
    <GitHostInstancesPanel
      workspaceId={workspaceId}
      role={role}
      namespace="gitlabInstances"
      endpointSegment="gitlab-instances"
    />
  );
}
