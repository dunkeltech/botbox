// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useParams } from 'next/navigation';

import { BuildRunView } from '@/components/builds/BuildRunView';
import { AppShell } from '@/components/shell/AppShell';
import { useAuth } from '@/context/AuthContext';

/** One build run with its steps, gates and decisions. */
export default function BuildRunPage() {
  const { activeWorkspace } = useAuth();
  const params = useParams<{ runId: string }>();
  return (
    <AppShell>
      {activeWorkspace ? (
        <BuildRunView
          key={params.runId}
          workspaceId={activeWorkspace.id}
          runId={params.runId}
        />
      ) : null}
    </AppShell>
  );
}
