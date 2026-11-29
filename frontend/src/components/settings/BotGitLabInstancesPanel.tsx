// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { BotGitHostInstancesPanel } from './GitHostInstancesPanel';

/** Assigns workspace-approved GitLab origins to one bot without changing network permissions. */
export function BotGitLabInstancesPanel({
  workspaceId,
  botId,
  canManage,
}: {
  workspaceId: string;
  botId: string;
  canManage: boolean;
}) {
  return (
    <BotGitHostInstancesPanel
      workspaceId={workspaceId}
      botId={botId}
      canManage={canManage}
      namespace="gitlabInstances"
      endpointSegment="gitlab-instances"
    />
  );
}
