// SPDX-License-Identifier: AGPL-3.0-only

package groups

import (
	"math"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestClipUTF8KeepsTheNewestBytes(t *testing.T) {
	text := stringsRepeat("a", 8190) + "é" + "Z"
	got := clipUTF8(text, 8192)
	if len(got) > 8192 {
		t.Fatalf("len=%d", len(got))
	}
	if got[len(got)-1] != 'Z' {
		t.Fatalf("dropped the newest byte: %q", got[len(got)-8:])
	}
	if !utf8Valid(got) {
		t.Fatal("cut inside a rune")
	}
}

func TestInt32CounterRejectsOutOfRange(t *testing.T) {
	if _, err := int32Counter(-1); err == nil {
		t.Fatal("accepted a negative counter")
	}
	if _, err := int32Counter(math.MaxInt32 + 1); err == nil {
		t.Fatal("accepted a counter above int32")
	}
	got, err := int32Counter(20)
	if err != nil || got != 20 {
		t.Fatalf("got %d err=%v", got, err)
	}
}

func stringsRepeat(s string, n int) string {
	out := make([]byte, 0, len(s)*n)
	for range n {
		out = append(out, s...)
	}
	return string(out)
}

func utf8Valid(s string) bool {
	return len(clipUTF8(s, len(s))) == len(s)
}

func TestUnseenMessagesSkipsSeenAndOwnRows(t *testing.T) {
	self, peer, human := uuid.New(), uuid.New(), uuid.New()
	row := func(position int64, kind string, id uuid.UUID) db.ListGroupTranscriptRow {
		out := db.ListGroupTranscriptRow{Position: position, SenderType: kind, Kind: "text", Content: "m"}
		if kind == "bot" {
			out.SenderBotID = pgtype.UUID{Bytes: id, Valid: true}
		} else {
			out.SenderUserID = pgtype.UUID{Bytes: id, Valid: true}
		}
		return out
	}
	rows := []db.ListGroupTranscriptRow{
		row(10, "user", human), row(11, "bot", self), row(12, "bot", peer),
		row(13, "bot", self), row(14, "user", human), row(15, "bot", peer),
	}
	tests := []struct {
		name   string
		cursor int64
		want   []int64
	}{
		{name: "after cursor without own replies", cursor: 12, want: []int64{14, 15}},
		{name: "cursor at the end", cursor: 15, want: nil},
		{name: "cursor beyond the end", cursor: 99, want: nil},
		{name: "cursor before the start", cursor: 1, want: []int64{10, 12, 14, 15}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := unseenMessages(rows, tt.cursor, self)
			if len(got) != len(tt.want) {
				t.Fatalf("got %d rows, want %v", len(got), tt.want)
			}
			for i, position := range tt.want {
				if got[i].Position != position {
					t.Fatalf("row %d position=%d, want %d", i, got[i].Position, position)
				}
			}
		})
	}
}
