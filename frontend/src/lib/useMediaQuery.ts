// SPDX-License-Identifier: AGPL-3.0-only

'use client';

import { useCallback, useSyncExternalStore } from 'react';

/**
 * Reports whether a CSS media query matches. Server renders and browsers
 * without matchMedia report false, so the first paint always uses the narrow
 * layout and never causes a hydration mismatch.
 */
export function useMediaQuery(query: string): boolean {
  const subscribe = useCallback(
    (onChange: () => void) => {
      if (typeof window === 'undefined' || !window.matchMedia) {
        return () => {};
      }
      const list = window.matchMedia(query);
      list.addEventListener?.('change', onChange);
      return () => list.removeEventListener?.('change', onChange);
    },
    [query],
  );

  const getSnapshot = useCallback(() => {
    if (typeof window === 'undefined' || !window.matchMedia) {
      return false;
    }
    return Boolean(window.matchMedia(query)?.matches);
  }, [query]);

  return useSyncExternalStore(subscribe, getSnapshot, () => false);
}
