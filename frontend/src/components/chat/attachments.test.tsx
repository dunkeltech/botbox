// SPDX-License-Identifier: AGPL-3.0-only

import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react';
import { NextIntlClientProvider } from 'next-intl';
import type { ReactNode } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { DirectMessageComposer } from '@/components/chat/DirectMessageComposer';
import { MessageAttachments } from '@/components/chat/MessageAttachments';
import { GroupMessageComposer } from '@/components/team/GroupMessageComposer';
import * as apiClient from '@/lib/api-client';
import messages from '../../../messages/en.json';

function renderWithIntl(child: ReactNode) {
  return render(
    <NextIntlClientProvider locale="en" messages={messages}>
      {child}
    </NextIntlClientProvider>,
  );
}

function makeFile(name: string, type: string, size = 32): File {
  const bytes = new Uint8Array(size);
  return new File([bytes], name, { type });
}

describe('Chat image attachments UI', () => {
  let blobCounter = 0;
  const revokeSpy = vi.fn();

  beforeEach(() => {
    blobCounter = 0;
    revokeSpy.mockReset();
    vi.stubGlobal('URL', {
      ...URL,
      createObjectURL: vi.fn(() => `blob:test-${++blobCounter}`),
      revokeObjectURL: revokeSpy,
    });
  });

  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it('uploads via file picker, supports image-only submit, and deletes removed drafts in DirectMessageComposer', async () => {
    const uploadSpy = vi
      .spyOn(apiClient, 'uploadChatAttachment')
      .mockImplementation((_path, file) =>
        Promise.resolve({
          id: `att-${file.name}`,
          filename: file.name,
          mimeType: 'image/png',
          sizeBytes: file.size,
          width: 100,
          height: 80,
        }),
      );
    const deleteSpy = vi
      .spyOn(apiClient, 'deleteChatAttachment')
      .mockResolvedValue();
    const postMessage = vi.fn().mockResolvedValue({});
    const onSent = vi.fn().mockResolvedValue(undefined);

    const { container } = renderWithIntl(
      <DirectMessageComposer
        name="Atlas"
        canChat
        showPrivacyHint={false}
        attachmentsBasePath="/api/workspaces/ws/conversations/conv/attachments"
        postMessage={postMessage}
        onSent={onSent}
        onSendError={vi.fn()}
      />,
    );

    const fileInput = container.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement;
    const png1 = makeFile('first.png', 'image/png');
    const png2 = makeFile('second.png', 'image/png');
    fireEvent.change(fileInput, { target: { files: [png1, png2] } });

    await waitFor(() => {
      expect(screen.getByText('first.png')).toBeTruthy();
      expect(screen.getByText('second.png')).toBeTruthy();
    });
    expect(uploadSpy).toHaveBeenCalledTimes(2);

    // Removing the first draft calls DELETE without affecting the second draft.
    fireEvent.click(screen.getByRole('button', { name: 'Remove first.png' }));
    await waitFor(() => {
      expect(deleteSpy).toHaveBeenCalledWith(
        '/api/workspaces/ws/conversations/conv/attachments/att-first.png',
      );
    });
    expect(screen.queryByText('first.png')).toBeNull();

    // Submit with empty text sends only the remaining attachment ID without DELETE.
    fireEvent.click(screen.getByRole('button', { name: 'Send' }));
    await waitFor(() => {
      expect(postMessage).toHaveBeenCalledWith('', ['att-second.png']);
    });
    expect(onSent).toHaveBeenCalledTimes(1);
    expect(deleteSpy).toHaveBeenCalledTimes(1);
  });

  it('rejects oversized, unsupported MIME, and >4 files with amber errors', async () => {
    const uploadSpy = vi
      .spyOn(apiClient, 'uploadChatAttachment')
      .mockImplementation((_path, file) =>
        Promise.resolve({
          id: `att-${file.name}`,
          filename: file.name,
          mimeType: 'image/png',
          sizeBytes: file.size,
          width: 10,
          height: 10,
        }),
      );

    const { container } = renderWithIntl(
      <GroupMessageComposer
        canPost
        targets={[]}
        attachmentsBasePath="/api/workspaces/ws/groups/grp/attachments"
        postMessage={vi.fn().mockResolvedValue({})}
        onSent={vi.fn().mockResolvedValue(undefined)}
      />,
    );

    const fileInput = container.querySelector(
      'input[type="file"]',
    ) as HTMLInputElement;

    // Unsupported SVG
    fireEvent.change(fileInput, {
      target: { files: [makeFile('bad.svg', 'image/svg+xml')] },
    });
    expect(screen.getByRole('alert').textContent).toContain(
      'Only PNG, JPEG, WebP, and GIF images are supported.',
    );
    expect(uploadSpy).not.toHaveBeenCalled();

    // >5 MiB
    fireEvent.change(fileInput, {
      target: {
        files: [makeFile('huge.png', 'image/png', 5 * 1024 * 1024 + 1)],
      },
    });
    expect(screen.getByRole('alert').textContent).toContain(
      'Each image must be 5 MiB or smaller.',
    );

    // 5 valid files -> first 4 upload, 5th rejected with tooMany alert
    fireEvent.change(fileInput, {
      target: {
        files: [1, 2, 3, 4, 5].map((i) => makeFile(`img${i}.png`, 'image/png')),
      },
    });
    await waitFor(() => {
      expect(uploadSpy).toHaveBeenCalledTimes(4);
    });
    expect(screen.getByRole('alert').textContent).toContain(
      'You can attach up to 4 images per message.',
    );
  });

  it('supports clipboard paste and drag-and-drop image staging', async () => {
    const uploadSpy = vi
      .spyOn(apiClient, 'uploadChatAttachment')
      .mockImplementation((_path, file) =>
        Promise.resolve({
          id: `att-${file.name}`,
          filename: file.name,
          mimeType: 'image/png',
          sizeBytes: file.size,
          width: 20,
          height: 20,
        }),
      );

    const { container } = renderWithIntl(
      <GroupMessageComposer
        canPost
        targets={[]}
        attachmentsBasePath="/api/workspaces/ws/groups/grp/attachments"
        postMessage={vi.fn().mockResolvedValue({})}
        onSent={vi.fn().mockResolvedValue(undefined)}
      />,
    );

    const textarea = screen.getByRole('textbox');
    const pasted = makeFile('pasted.png', 'image/png');
    fireEvent.paste(textarea, {
      clipboardData: {
        items: [
          {
            kind: 'file',
            type: 'image/png',
            getAsFile: () => pasted,
          },
        ],
      },
    });
    await waitFor(() => {
      expect(screen.getByText('pasted.png')).toBeTruthy();
    });

    const dropTarget = container.querySelector('form > div')!;
    const dropped = makeFile('dropped.png', 'image/png');
    fireEvent.drop(dropTarget, {
      dataTransfer: {
        types: ['Files'],
        files: [dropped],
      },
    });
    await waitFor(() => {
      expect(screen.getByText('dropped.png')).toBeTruthy();
    });
    expect(uploadSpy).toHaveBeenCalledTimes(2);
  });

  it('renders MessageAttachments via requestBlob, opens Lightbox, navigates, and closes on Escape', async () => {
    vi.spyOn(apiClient, 'requestBlob').mockResolvedValue(
      new Blob([new Uint8Array([1, 2, 3])], { type: 'image/png' }),
    );

    const { unmount } = renderWithIntl(
      <MessageAttachments
        basePath="/api/workspaces/ws/conversations/conv/attachments"
        attachments={[
          {
            id: 'att-1',
            filename: 'one.png',
            mimeType: 'image/png',
            sizeBytes: 100,
            width: 320,
            height: 200,
          },
          {
            id: 'att-2',
            filename: 'two.png',
            mimeType: 'image/png',
            sizeBytes: 200,
            width: 640,
            height: 480,
          },
        ]}
      />,
    );

    const openBtn = await screen.findByRole('button', {
      name: 'View image one.png',
    });
    fireEvent.click(openBtn);

    const dialog = screen.getByRole('dialog', { name: 'one.png' });
    expect(dialog).toBeTruthy();
    expect(screen.getByRole('link', { name: 'Download one.png' })).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Next image' }));
    expect(screen.getByRole('dialog', { name: 'two.png' })).toBeTruthy();

    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.queryByRole('dialog')).toBeNull();

    unmount();
    expect(revokeSpy).toHaveBeenCalled();
  });
});
