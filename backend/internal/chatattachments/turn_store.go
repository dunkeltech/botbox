// SPDX-License-Identifier: AGPL-3.0-only

package chatattachments

import (
	"context"
	"errors"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	// ErrTurnUnavailable indicates the turn is missing, not running, stopped, or belongs to another bot.
	ErrTurnUnavailable = errors.New("chat attachment unavailable for this bot or turn")
	// ErrTurnAttachmentLimit indicates the bot already attached MaxAttachmentsPerMessage images in this turn.
	ErrTurnAttachmentLimit = errors.New("attachment limit reached for this turn")
)

// StagedAttachment is the metadata returned to a bot after staging a chat image.
type StagedAttachment struct {
	AttachmentID uuid.UUID `json:"attachment_id"`
	Filename     string    `json:"filename"`
	MimeType     string    `json:"mime_type"`
	Width        int32     `json:"width"`
	Height       int32     `json:"height"`
	SizeBytes    int32     `json:"size_bytes"`
}

// StageBotTurnAttachment validates data, verifies the bot owns an active running
// turn in the workspace, enforces MaxAttachmentsPerMessage, and stores the image
// as a pending attachment for that turn.
func StageBotTurnAttachment(
	ctx context.Context,
	pool *pgxpool.Pool,
	workspaceID, botID, turnID uuid.UUID,
	rawFilename string,
	data []byte,
) (StagedAttachment, error) {
	if pool == nil || workspaceID == uuid.Nil || botID == uuid.Nil || turnID == uuid.Nil {
		return StagedAttachment{}, ErrTurnUnavailable
	}
	info, err := DetectAndInspect(data)
	if err != nil {
		return StagedAttachment{}, err
	}
	filename := SanitizeFilename(rawFilename, info.Ext)

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	tx, err := pool.Begin(ctx)
	if err != nil {
		return StagedAttachment{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	q := db.New(tx)
	wsPG := pgtype.UUID{Bytes: workspaceID, Valid: true}
	botPG := pgtype.UUID{Bytes: botID, Valid: true}
	turnPG := pgtype.UUID{Bytes: turnID, Valid: true}

	turn, err := q.LockRunningBotTurnForAttachment(ctx, db.LockRunningBotTurnForAttachmentParams{
		WorkspaceID: wsPG,
		ID:          turnPG,
		BotID:       botPG,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return StagedAttachment{}, ErrTurnUnavailable
	}
	if err != nil {
		return StagedAttachment{}, err
	}

	runtime, err := q.GetBotRuntime(ctx, db.GetBotRuntimeParams{
		WorkspaceID: wsPG,
		ID:          botPG,
	})
	if err != nil {
		return StagedAttachment{}, err
	}
	if runtime.Paused || runtime.Controlled {
		return StagedAttachment{}, ErrTurnUnavailable
	}

	count, err := q.CountTurnChatAttachments(ctx, db.CountTurnChatAttachmentsParams{
		WorkspaceID: wsPG,
		TurnID:      turnPG,
	})
	if err != nil {
		return StagedAttachment{}, err
	}
	if count >= MaxAttachmentsPerMessage {
		return StagedAttachment{}, ErrTurnAttachmentLimit
	}

	row, err := q.CreateBotTurnChatAttachment(ctx, db.CreateBotTurnChatAttachmentParams{
		WorkspaceID:     wsPG,
		ConversationID:  turn.ConversationID,
		TurnID:          turnPG,
		UploadedByBotID: botPG,
		Filename:        filename,
		MimeType:        info.MIME,
		SizeBytes:       info.SizeBytes,
		Width:           info.Width,
		Height:          info.Height,
		Sha256:          info.SHA256[:],
		Data:            data,
		Position:        int16(count), // #nosec G115 -- bounded by MaxAttachmentsPerMessage
	})
	if err != nil {
		return StagedAttachment{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return StagedAttachment{}, err
	}
	return StagedAttachment{
		AttachmentID: uuid.UUID(row.ID.Bytes),
		Filename:     row.Filename,
		MimeType:     row.MimeType,
		Width:        row.Width,
		Height:       row.Height,
		SizeBytes:    row.SizeBytes,
	}, nil
}
