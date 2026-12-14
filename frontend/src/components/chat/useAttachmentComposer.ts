// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import type { ClipboardEvent, DragEvent } from 'react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  ApiClientError,
  deleteChatAttachment,
  uploadChatAttachment,
} from '@/lib/api-client';
import type { components } from '@/types/openapi.gen';

export type ChatAttachment = components['schemas']['ChatAttachment'];

export const MAX_CHAT_ATTACHMENTS = 4;
export const MAX_CHAT_ATTACHMENT_BYTES = 5 * 1024 * 1024;
export const ALLOWED_IMAGE_MIME_TYPES = new Set([
  'image/png',
  'image/jpeg',
  'image/webp',
  'image/gif',
]);

const ALLOWED_EXTENSIONS = /\.(png|jpe?g|webp|gif)$/i;

export type AttachmentErrorKey =
  'tooMany' | 'tooLarge' | 'unsupportedType' | 'uploadFailed';

export interface StagedDraftAttachment {
  localId: string;
  filename: string;
  sizeBytes: number;
  mimeType: string;
  previewUrl: string;
  status: 'uploading' | 'ready';
  uploaded?: ChatAttachment;
}

function isSupportedImageFile(file: File): boolean {
  if (file.type) {
    return ALLOWED_IMAGE_MIME_TYPES.has(file.type.toLowerCase());
  }
  return ALLOWED_EXTENSIONS.test(file.name);
}

function mapUploadErrorKey(err: unknown): AttachmentErrorKey {
  if (err instanceof ApiClientError) {
    if (err.status === 413 || err.code === 'attachment.too_large') {
      return 'tooLarge';
    }
    if (
      err.code === 'attachment.unsupported_type' ||
      err.code === 'attachment.invalid_image'
    ) {
      return 'unsupportedType';
    }
  }
  return 'uploadFailed';
}

function revokeAll(items: StagedDraftAttachment[]) {
  for (const item of items) {
    URL.revokeObjectURL(item.previewUrl);
  }
}

/**
 * Manages draft image uploads (picker, drag-and-drop, clipboard paste),
 * client pre-validation, draft deletion, and object URL lifecycle for a composer.
 */
export function useAttachmentComposer({
  attachmentsBasePath,
  canAttach,
}: {
  attachmentsBasePath?: string;
  canAttach: boolean;
}) {
  const [items, setItems] = useState<StagedDraftAttachment[]>([]);
  const [errorKey, setErrorKey] = useState<AttachmentErrorKey | null>(null);
  const [dragDepth, setDragDepth] = useState(0);

  const itemsRef = useRef<StagedDraftAttachment[]>(items);
  itemsRef.current = items;
  const cancelledIdsRef = useRef<Set<string>>(new Set());
  const generationRef = useRef(0);
  const basePathRef = useRef(attachmentsBasePath);
  basePathRef.current = attachmentsBasePath;

  // Reset staged drafts cleanly when switching conversations.
  useEffect(() => {
    generationRef.current += 1;
    cancelledIdsRef.current.clear();
    revokeAll(itemsRef.current);
    setItems([]);
    setErrorKey(null);
    setDragDepth(0);
  }, [attachmentsBasePath]);

  // Revoke remaining preview URLs on unmount.
  useEffect(() => {
    return () => {
      generationRef.current += 1;
      revokeAll(itemsRef.current);
    };
  }, []);

  const addFiles = useCallback(
    async (fileList: FileList | File[]) => {
      const targetPath = basePathRef.current;
      if (!canAttach || !targetPath) return;

      const files = Array.from(fileList);
      if (files.length === 0) return;

      setErrorKey(null);
      let available = MAX_CHAT_ATTACHMENTS - itemsRef.current.length;
      if (available <= 0) {
        setErrorKey('tooMany');
        return;
      }

      const toUpload: Array<{
        localId: string;
        file: File;
        previewUrl: string;
      }> = [];
      let firstError: AttachmentErrorKey | null = null;

      for (const file of files) {
        if (available <= 0) {
          firstError ??= 'tooMany';
          continue;
        }
        if (!isSupportedImageFile(file)) {
          firstError ??= 'unsupportedType';
          continue;
        }
        if (file.size <= 0 || file.size > MAX_CHAT_ATTACHMENT_BYTES) {
          firstError ??= 'tooLarge';
          continue;
        }
        available -= 1;
        const localId = crypto.randomUUID();
        const previewUrl = URL.createObjectURL(file);
        toUpload.push({ localId, file, previewUrl });
      }

      if (firstError) {
        setErrorKey(firstError);
      }
      if (toUpload.length === 0) return;

      const generation = generationRef.current;
      setItems((prev) => [
        ...prev,
        ...toUpload.map(({ localId, file, previewUrl }) => ({
          localId,
          filename: file.name || 'image',
          sizeBytes: file.size,
          mimeType: file.type || 'image/png',
          previewUrl,
          status: 'uploading' as const,
        })),
      ]);

      await Promise.all(
        toUpload.map(async ({ localId, file, previewUrl }) => {
          try {
            const uploaded = await uploadChatAttachment(targetPath, file);
            const removedMidFlight =
              cancelledIdsRef.current.has(localId) ||
              generation !== generationRef.current;
            if (removedMidFlight) {
              cancelledIdsRef.current.delete(localId);
              void deleteChatAttachment(
                `${targetPath}/${encodeURIComponent(uploaded.id)}`,
              ).catch(() => {});
              return;
            }
            setItems((prev) =>
              prev.map((item) =>
                item.localId === localId
                  ? {
                      ...item,
                      filename: uploaded.filename,
                      sizeBytes: uploaded.sizeBytes,
                      mimeType: uploaded.mimeType,
                      status: 'ready',
                      uploaded,
                    }
                  : item,
              ),
            );
          } catch (err) {
            if (generation !== generationRef.current) return;
            URL.revokeObjectURL(previewUrl);
            cancelledIdsRef.current.delete(localId);
            setItems((prev) => prev.filter((item) => item.localId !== localId));
            setErrorKey(mapUploadErrorKey(err));
          }
        }),
      );
    },
    [canAttach],
  );

  const removeItem = useCallback((localId: string) => {
    const existing = itemsRef.current.find((item) => item.localId === localId);
    if (!existing) return;

    URL.revokeObjectURL(existing.previewUrl);
    if (existing.status === 'uploading') {
      cancelledIdsRef.current.add(localId);
    } else if (existing.uploaded && basePathRef.current) {
      void deleteChatAttachment(
        `${basePathRef.current}/${encodeURIComponent(existing.uploaded.id)}`,
      ).catch(() => {});
    }
    setItems((prev) => prev.filter((item) => item.localId !== localId));
  }, []);

  const clearAfterSend = useCallback(() => {
    cancelledIdsRef.current.clear();
    revokeAll(itemsRef.current);
    setItems([]);
    setErrorKey(null);
  }, []);

  const handlePaste = useCallback(
    (event: ClipboardEvent<HTMLElement>) => {
      if (!canAttach || !basePathRef.current) return;
      const clipboardItems = event.clipboardData?.items;
      if (!clipboardItems) return;
      const pastedImages: File[] = [];
      for (const entry of Array.from(clipboardItems)) {
        if (entry.kind === 'file' && entry.type.startsWith('image/')) {
          const file = entry.getAsFile();
          if (file) pastedImages.push(file);
        }
      }
      if (pastedImages.length === 0) return;
      event.preventDefault();
      void addFiles(pastedImages);
    },
    [addFiles, canAttach],
  );

  const handleDragEnter = useCallback(
    (event: DragEvent<HTMLElement>) => {
      if (!canAttach || !basePathRef.current) return;
      if (!Array.from(event.dataTransfer.types).includes('Files')) return;
      event.preventDefault();
      setDragDepth((n) => n + 1);
    },
    [canAttach],
  );

  const handleDragOver = useCallback(
    (event: DragEvent<HTMLElement>) => {
      if (!canAttach || !basePathRef.current) return;
      if (!Array.from(event.dataTransfer.types).includes('Files')) return;
      event.preventDefault();
    },
    [canAttach],
  );

  const handleDragLeave = useCallback(
    (event: DragEvent<HTMLElement>) => {
      if (!canAttach || !basePathRef.current) return;
      if (!Array.from(event.dataTransfer.types).includes('Files')) return;
      event.preventDefault();
      setDragDepth((n) => Math.max(0, n - 1));
    },
    [canAttach],
  );

  const handleDrop = useCallback(
    (event: DragEvent<HTMLElement>) => {
      if (!canAttach || !basePathRef.current) return;
      if (!Array.from(event.dataTransfer.types).includes('Files')) return;
      event.preventDefault();
      setDragDepth(0);
      if (event.dataTransfer.files.length > 0) {
        void addFiles(event.dataTransfer.files);
      }
    },
    [addFiles, canAttach],
  );

  const attachmentIds = useMemo(
    () =>
      items
        .filter((item) => item.status === 'ready' && item.uploaded)
        .map((item) => item.uploaded!.id),
    [items],
  );

  const isUploading = items.some((item) => item.status === 'uploading');

  return {
    items,
    attachmentIds,
    isUploading,
    isDragging: dragDepth > 0,
    errorKey,
    dismissError: () => setErrorKey(null),
    addFiles,
    removeItem,
    clearAfterSend,
    handlePaste,
    dragHandlers: {
      onDragEnter: handleDragEnter,
      onDragOver: handleDragOver,
      onDragLeave: handleDragLeave,
      onDrop: handleDrop,
    },
  };
}
