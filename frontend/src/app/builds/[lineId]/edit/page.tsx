// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useTranslations } from 'next-intl';
import { useParams } from 'next/navigation';

import { BuildLineWizard } from '@/components/builds/BuildLineWizard';
import { useBuildLine } from '@/components/builds/useBuilds';
import { AppShell } from '@/components/shell/AppShell';
import { Alert } from '@/components/ui';
import { useAuth } from '@/context/AuthContext';
import { resolveErrorKey } from '@/lib/errors';

function EditLineContent({
  workspaceId,
  lineId,
}: {
  workspaceId: string;
  lineId: string;
}) {
  const { activeWorkspace, user } = useAuth();
  const errors = useTranslations('errors');
  const line = useBuildLine(workspaceId, lineId);
  if (line.isError) {
    return (
      <div className="mx-auto w-full max-w-[1360px] px-4 py-8 sm:px-6">
        <Alert>{errors(resolveErrorKey(line.error))}</Alert>
      </div>
    );
  }
  if (!line.data || !activeWorkspace || !user) return null;
  return (
    <BuildLineWizard
      key={line.data.id}
      workspaceId={workspaceId}
      role={activeWorkspace.role}
      userId={user.id}
      line={line.data}
    />
  );
}

/** Wizard that edits an existing build line. */
export default function EditBuildLinePage() {
  const { activeWorkspace } = useAuth();
  const params = useParams<{ lineId: string }>();
  return (
    <AppShell>
      {activeWorkspace ? (
        <EditLineContent
          workspaceId={activeWorkspace.id}
          lineId={params.lineId}
        />
      ) : null}
    </AppShell>
  );
}
