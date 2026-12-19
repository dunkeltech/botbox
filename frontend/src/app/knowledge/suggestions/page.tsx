// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { KnowledgeSuggestionsView } from '@/components/knowledge/KnowledgeSuggestionsView';
import { AppShell } from '@/components/shell/AppShell';
import { useAuth } from '@/context/AuthContext';

function SuggestionsContent() {
  const { activeWorkspace } = useAuth();
  if (!activeWorkspace) return null;
  return (
    <KnowledgeSuggestionsView
      key={activeWorkspace.id}
      workspaceId={activeWorkspace.id}
      role={activeWorkspace.role}
    />
  );
}

/** Review of knowledge that bots want to share with the whole workspace. */
export default function KnowledgeSuggestionsPage() {
  return (
    <AppShell>
      <SuggestionsContent />
    </AppShell>
  );
}
