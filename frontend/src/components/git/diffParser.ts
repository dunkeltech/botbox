// SPDX-License-Identifier: AGPL-3.0-only

/** Single line inside a unified diff hunk. */
export interface DiffLine {
  type: 'context' | 'add' | 'del';
  oldLine: number | null;
  newLine: number | null;
  content: string;
}

/** Parsed hunk (`@@ -a,b +c,d @@ ...`) from a unified diff. */
export interface DiffHunk {
  header: string;
  lines: DiffLine[];
}

/** Parsed per-file diff section. */
export interface ParsedFileDiff {
  path: string;
  oldPath?: string;
  binary: boolean;
  truncated: boolean;
  hunks: DiffHunk[];
}

/** One aligned row pair for side-by-side (`split`) diff rendering. */
export interface SplitDiffRow {
  left: DiffLine | null;
  right: DiffLine | null;
}

const HUNK_HEADER_RE = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@(.*)$/;

/** Parses unified `git diff` text into per-file sections and hunks. */
export function parseUnifiedDiff(diffText: string): ParsedFileDiff[] {
  if (!diffText.trim()) {
    return [];
  }

  const lines = diffText.split('\n');
  const files: ParsedFileDiff[] = [];
  let currentFile: ParsedFileDiff | null = null;
  let currentHunk: DiffHunk | null = null;
  let oldNum = 0;
  let newNum = 0;

  const flushHunk = () => {
    if (currentFile && currentHunk) {
      currentFile.hunks.push(currentHunk);
    }
    currentHunk = null;
  };

  const flushFile = () => {
    flushHunk();
    if (currentFile) {
      files.push(currentFile);
    }
    currentFile = null;
  };

  for (const rawLine of lines) {
    const line = rawLine.endsWith('\r') ? rawLine.slice(0, -1) : rawLine;

    if (line.startsWith('diff --git ')) {
      flushFile();
      currentFile = {
        path: extractHeaderPath(line),
        binary: false,
        truncated: false,
        hunks: [],
      };
      continue;
    }

    if (!currentFile) {
      continue;
    }

    if (line.startsWith('... diff truncated ...')) {
      currentFile.truncated = true;
      continue;
    }

    if (
      line.startsWith('Binary files ') ||
      line.startsWith('GIT binary patch')
    ) {
      currentFile.binary = true;
      continue;
    }

    if (line.startsWith('rename from ')) {
      currentFile.oldPath = line.slice('rename from '.length).trim();
      continue;
    }

    if (line.startsWith('rename to ')) {
      currentFile.path = line.slice('rename to '.length).trim();
      continue;
    }

    if (line.startsWith('--- ')) {
      const oldP = line.slice(4).trim();
      if (oldP.startsWith('a/')) {
        currentFile.oldPath = oldP.slice(2);
      }
      continue;
    }

    if (line.startsWith('+++ ')) {
      const newP = line.slice(4).trim();
      if (newP.startsWith('b/')) {
        currentFile.path = newP.slice(2);
      }
      continue;
    }

    const hunkMatch = HUNK_HEADER_RE.exec(line);
    if (hunkMatch) {
      flushHunk();
      oldNum = Number(hunkMatch[1]);
      newNum = Number(hunkMatch[2]);
      currentHunk = {
        header: line,
        lines: [],
      };
      continue;
    }

    if (!currentHunk) {
      continue;
    }

    if (line.startsWith('+')) {
      currentHunk.lines.push({
        type: 'add',
        oldLine: null,
        newLine: newNum,
        content: line.slice(1),
      });
      newNum += 1;
    } else if (line.startsWith('-')) {
      currentHunk.lines.push({
        type: 'del',
        oldLine: oldNum,
        newLine: null,
        content: line.slice(1),
      });
      oldNum += 1;
    } else if (line.startsWith(' ')) {
      currentHunk.lines.push({
        type: 'context',
        oldLine: oldNum,
        newLine: newNum,
        content: line.slice(1),
      });
      oldNum += 1;
      newNum += 1;
    }
  }

  flushFile();
  return files;
}

/** Pairs contiguous deletions and additions into side-by-side (`split`) rows. */
export function toSplitRows(hunk: DiffHunk): SplitDiffRow[] {
  const rows: SplitDiffRow[] = [];
  let i = 0;

  while (i < hunk.lines.length) {
    const line = hunk.lines[i];
    if (!line) break;
    if (line.type === 'context') {
      rows.push({ left: line, right: line });
      i += 1;
      continue;
    }

    const dels: DiffLine[] = [];
    while (i < hunk.lines.length) {
      const candidate = hunk.lines[i];
      if (!candidate || candidate.type !== 'del') break;
      dels.push(candidate);
      i += 1;
    }
    const adds: DiffLine[] = [];
    while (i < hunk.lines.length) {
      const candidate = hunk.lines[i];
      if (!candidate || candidate.type !== 'add') break;
      adds.push(candidate);
      i += 1;
    }

    const maxLen = Math.max(dels.length, adds.length);
    for (let k = 0; k < maxLen; k += 1) {
      rows.push({
        left: dels[k] ?? null,
        right: adds[k] ?? null,
      });
    }
  }

  return rows;
}

/** Deduplicates and preserves order across branch candidate lists (local/remote + resolved base). */
export function mergeBaseBranchCandidates(
  ...lists: Array<ReadonlyArray<string | undefined | null> | undefined | null>
): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const list of lists) {
    if (!list) continue;
    for (const raw of list) {
      const value = raw?.trim();
      if (!value || seen.has(value)) continue;
      seen.add(value);
      out.push(value);
    }
  }
  return out;
}

function extractHeaderPath(header: string): string {
  const idx = header.lastIndexOf(' b/');
  if (idx >= 0) {
    return header.slice(idx + 3).trim();
  }
  return '';
}
