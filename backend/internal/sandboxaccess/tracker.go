// SPDX-License-Identifier: AGPL-3.0-only

package sandboxaccess

import (
	"context"
	"io"
	"sync"
	"sync/atomic"

	"github.com/google/uuid"
)

type activeStream struct {
	grantID     uuid.UUID
	workspaceID uuid.UUID
	sourceBotID uuid.UUID
	destBotID   uuid.UUID
	cancel      context.CancelFunc
	closer      io.Closer
	revoked     atomic.Bool
}

// StreamRegistry tracks active inter-sandbox HTTP streams so revoking a grant or
// deleting a bot closes in-flight connections immediately.
type StreamRegistry struct {
	mu      sync.Mutex
	streams map[*activeStream]struct{}
}

// NewStreamRegistry creates an empty registry for active inter-sandbox streams.
func NewStreamRegistry() *StreamRegistry {
	return &StreamRegistry{
		streams: make(map[*activeStream]struct{}),
	}
}

// Handle represents one registered active stream.
type Handle struct {
	registry *StreamRegistry
	entry    *activeStream
}

// WasRevoked reports whether this stream was explicitly aborted by grant revocation or bot removal.
func (h *Handle) WasRevoked() bool {
	if h == nil || h.entry == nil {
		return false
	}
	return h.entry.revoked.Load()
}

// Close removes the handle from the registry.
func (h *Handle) Close() {
	if h == nil || h.registry == nil || h.entry == nil {
		return
	}
	h.registry.mu.Lock()
	delete(h.registry.streams, h.entry)
	h.registry.mu.Unlock()
}

// Register tracks an active stream and returns a handle that must be closed when finished.
func (r *StreamRegistry) Register(
	grantID, workspaceID, sourceBotID, destBotID uuid.UUID,
	cancel context.CancelFunc,
	closer io.Closer,
) *Handle {
	if r == nil {
		return &Handle{}
	}
	entry := &activeStream{
		grantID:     grantID,
		workspaceID: workspaceID,
		sourceBotID: sourceBotID,
		destBotID:   destBotID,
		cancel:      cancel,
		closer:      closer,
	}
	r.mu.Lock()
	if r.streams == nil {
		r.streams = make(map[*activeStream]struct{})
	}
	r.streams[entry] = struct{}{}
	r.mu.Unlock()
	return &Handle{registry: r, entry: entry}
}

// RevokeGrant cancels and closes every active stream associated with grantID.
func (r *StreamRegistry) RevokeGrant(grantID uuid.UUID) int {
	if r == nil || grantID == uuid.Nil {
		return 0
	}
	return r.abortMatching(func(s *activeStream) bool {
		return s.grantID == grantID
	})
}

// RevokeBot cancels and closes every active stream where botID is either source or destination.
func (r *StreamRegistry) RevokeBot(workspaceID, botID uuid.UUID) int {
	if r == nil || workspaceID == uuid.Nil || botID == uuid.Nil {
		return 0
	}
	return r.abortMatching(func(s *activeStream) bool {
		return s.workspaceID == workspaceID && (s.sourceBotID == botID || s.destBotID == botID)
	})
}

func (r *StreamRegistry) abortMatching(match func(*activeStream) bool) int {
	var victims []*activeStream
	r.mu.Lock()
	for entry := range r.streams {
		if match(entry) {
			victims = append(victims, entry)
			delete(r.streams, entry)
		}
	}
	r.mu.Unlock()

	for _, entry := range victims {
		entry.revoked.Store(true)
		if entry.cancel != nil {
			entry.cancel()
		}
		if entry.closer != nil {
			_ = entry.closer.Close()
		}
	}
	return len(victims)
}
