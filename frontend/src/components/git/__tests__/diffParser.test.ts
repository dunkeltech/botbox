// SPDX-License-Identifier: AGPL-3.0-only

import { describe, expect, it } from 'vitest';

import { parseUnifiedDiff, toSplitRows } from '@/components/git/diffParser';

describe('diffParser', () => {
  it('returns empty array for blank diff', () => {
    expect(parseUnifiedDiff('   \n')).toEqual([]);
  });

  it('parses hunks, line numbers, binary and truncated markers', () => {
    const raw = [
      'diff --git a/models/fetchmail.py b/models/fetchmail.py',
      'index 1111111..2222222 100644',
      '--- a/models/fetchmail.py',
      '+++ b/models/fetchmail.py',
      '@@ -10,3 +10,4 @@ def _fetch_mail(self):',
      '     conn = self.open()',
      '-    return conn.read()',
      '+    conn.retry = 3',
      '+    return conn.read_with_backoff()',
      'diff --git a/logo.png b/logo.png',
      'Binary files a/logo.png and b/logo.png differ',
      'diff --git a/big.txt b/big.txt',
      '--- a/big.txt',
      '+++ b/big.txt',
      '@@ -1,1 +1,2 @@',
      ' ok',
      '+more',
      '... diff truncated ...',
    ].join('\n');

    const files = parseUnifiedDiff(raw);
    expect(files).toHaveLength(3);
    const [first, second, third] = files;
    if (!first || !second || !third) {
      throw new Error('expected 3 parsed files');
    }
    expect(first.path).toBe('models/fetchmail.py');
    expect(first.hunks).toHaveLength(1);
    const firstHunk = first.hunks[0];
    if (!firstHunk) {
      throw new Error('expected 1 hunk');
    }
    expect(firstHunk.lines).toEqual([
      {
        type: 'context',
        oldLine: 10,
        newLine: 10,
        content: '    conn = self.open()',
      },
      {
        type: 'del',
        oldLine: 11,
        newLine: null,
        content: '    return conn.read()',
      },
      {
        type: 'add',
        oldLine: null,
        newLine: 11,
        content: '    conn.retry = 3',
      },
      {
        type: 'add',
        oldLine: null,
        newLine: 12,
        content: '    return conn.read_with_backoff()',
      },
    ]);

    const split = toSplitRows(firstHunk);
    expect(split).toHaveLength(3);
    expect(split[0]?.left?.content).toBe('    conn = self.open()');
    expect(split[0]?.right?.content).toBe('    conn = self.open()');
    expect(split[1]?.left?.type).toBe('del');
    expect(split[1]?.right?.type).toBe('add');
    expect(split[2]?.left).toBeNull();
    expect(split[2]?.right?.content).toBe(
      '    return conn.read_with_backoff()',
    );

    expect(second.binary).toBe(true);
    expect(third.truncated).toBe(true);
  });

  it('tracks renamed file oldPath and path', () => {
    const raw = [
      'diff --git a/old_name.py b/new_name.py',
      'similarity index 95%',
      'rename from old_name.py',
      'rename to new_name.py',
      '@@ -1 +1 @@',
      '-x = 1',
      '+x = 2',
    ].join('\n');

    const files = parseUnifiedDiff(raw);
    expect(files).toHaveLength(1);
    expect(files[0]?.oldPath).toBe('old_name.py');
    expect(files[0]?.path).toBe('new_name.py');
  });
});
