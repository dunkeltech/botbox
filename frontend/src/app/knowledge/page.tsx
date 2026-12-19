// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useRouter, useSearchParams } from 'next/navigation';
import { Suspense } from 'react';

import { KnowledgeView } from '@/components/knowledge/KnowledgeView';
import { AppShell } from '@/components/shell/AppShell';
import { useAuth } from '@/context/AuthContext';

function KnowledgeContent() {
  const { activeWorkspace } = useAuth();
  const router = useRouter();
  const entryId = useSearchParams().get('entry');
  if (!activeWorkspace) return null;

  return (
    <KnowledgeView
      key={activeWorkspace.id}
      workspaceId={activeWorkspace.id}
      workspaceName={activeWorkspace.name}
      role={activeWorkspace.role}
      entryId={entryId}
      onSelect={(id) =>
        router.push(
          id ? `/knowledge?entry=${encodeURIComponent(id)}` : '/knowledge',
          { scroll: false },
        )
      }
    />
  );
}

/**
 * Knowledge shared by all people and bots of the workspace. The open entry is
 * part of the URL, so a chat can link to it.
 */
export default function KnowledgePage() {
  return (
    <AppShell>
      <Suspense fallback={null}>
        <KnowledgeContent />
      </Suspense>
    </AppShell>
  );
}
