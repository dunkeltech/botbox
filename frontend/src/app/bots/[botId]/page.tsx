// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { AppShell } from '@/components/shell/AppShell';
import { BotWorkspaceView } from '@/components/workspace/BotWorkspaceView';

/**
 * Single bot workspace route hosting desktop noVNC viewport, terminal runner,
 * file browser, and sandbox controls. It fills the window like Team chat, so
 * the desktop and the chat get all the room the screen has.
 */
export default function BotWorkspacePage() {
  return (
    <AppShell variant="workspace">
      <BotWorkspaceView />
    </AppShell>
  );
}
