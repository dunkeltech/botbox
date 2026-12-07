// SPDX-License-Identifier: AGPL-3.0-only

package engine

import (
	"errors"
	"strings"
)

// replyText keeps independent assistant messages readable in the stored reply.
// Deltas within one message stay together and its complete snapshot is redundant.
type replyText struct {
	strings.Builder
	deltas bool
}

func (r *replyText) Add(ev Event) error {
	if (ev.Kind != EventKindTextDelta && ev.Kind != EventKindMessage) || ev.Text == "" {
		return nil
	}
	if ev.Kind == EventKindTextDelta || !r.deltas {
		separator := ""
		if r.Len() > 0 && !r.deltas {
			separator = "\n\n"
		}
		if r.Len()+len(separator)+len(ev.Text) > 1<<20 {
			return errors.New("turn output exceeds limit")
		}
		_, _ = r.WriteString(separator)
		_, _ = r.WriteString(ev.Text)
	}
	r.deltas = ev.Kind == EventKindTextDelta
	return nil
}
