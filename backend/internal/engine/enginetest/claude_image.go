// SPDX-License-Identifier: AGPL-3.0-only

package enginetest

import (
	"bytes"
	"errors"
	"fmt"
)

// claudeImageToolID is the Read call in testdata/claude_resume_image.jsonl.gz.
const claudeImageToolID = "toolu_fixture_05_0"

// ClaudeImageReads expands the recorded claude_resume_image fixture into one
// turn that opens the image n times. Each copy of the Read call and its
// 1.28 MB result gets its own tool ID, as separate reads in one turn would.
// The output limit tests need many image records, and recording them from the
// real CLI would add megabytes of base64 to git.
func ClaudeImageReads(fixture []byte, n int) ([]byte, error) {
	lines := bytes.Split(bytes.TrimSpace(fixture), []byte("\n"))
	if len(lines) != 12 || n < 1 {
		return nil, errors.New("unexpected claude image fixture")
	}
	call, result := lines[8], lines[9]
	if !bytes.Contains(call, []byte(`"name":"Read"`)) || !bytes.Contains(result, []byte(claudeImageToolID)) || len(result) <= 1<<20 {
		return nil, errors.New("claude image fixture no longer has the image Read")
	}
	var out bytes.Buffer
	for _, line := range lines[:8] {
		out.Write(line)
		out.WriteByte('\n')
	}
	for i := range n {
		id := []byte(fmt.Sprintf("toolu_fixture_05_%d", i))
		for _, line := range [][]byte{call, result} {
			out.Write(bytes.ReplaceAll(line, []byte(claudeImageToolID), id))
			out.WriteByte('\n')
		}
	}
	for _, line := range lines[10:] {
		out.Write(line)
		out.WriteByte('\n')
	}
	return out.Bytes(), nil
}
