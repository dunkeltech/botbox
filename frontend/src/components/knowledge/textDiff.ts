// SPDX-License-Identifier: AGPL-3.0-only

/** One line of a comparison between two knowledge texts. */
export interface TextDiffLine {
  type: 'same' | 'added' | 'removed';
  text: string;
}

/**
 * Compares two texts line by line. Entries have at most 4,000 characters, so
 * the quadratic table stays small and no diff library is needed.
 */
export function diffLines(before: string, after: string): TextDiffLine[] {
  const a = before.split('\n');
  const b = after.split('\n');
  // common[i][j] is the length of the longest common part of a[i..] and b[j..].
  const common = Array.from({ length: a.length + 1 }, () =>
    new Array<number>(b.length + 1).fill(0),
  );
  for (let i = a.length - 1; i >= 0; i--) {
    for (let j = b.length - 1; j >= 0; j--) {
      common[i]![j] =
        a[i] === b[j]
          ? common[i + 1]![j + 1]! + 1
          : Math.max(common[i + 1]![j]!, common[i]![j + 1]!);
    }
  }
  const out: TextDiffLine[] = [];
  let i = 0;
  let j = 0;
  while (i < a.length || j < b.length) {
    if (i < a.length && j < b.length && a[i] === b[j]) {
      out.push({ type: 'same', text: a[i]! });
      i++;
      j++;
    } else if (
      j >= b.length ||
      (i < a.length && common[i + 1]![j]! >= common[i]![j + 1]!)
    ) {
      out.push({ type: 'removed', text: a[i]! });
      i++;
    } else {
      out.push({ type: 'added', text: b[j]! });
      j++;
    }
  }
  return out;
}

/** Splits a comma-separated tag field and drops `#`, blanks and duplicates. */
export function parseTags(raw: string): string[] {
  const tags = raw
    .split(',')
    .map((part) => part.trim().replace(/^#+/, '').toLowerCase())
    .filter(Boolean);
  return [...new Set(tags)];
}
