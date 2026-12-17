// SPDX-License-Identifier: AGPL-3.0-only

package knowledge_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/knowledge"
	"github.com/dunkeltech/botbox/backend/internal/memory"
	"github.com/dunkeltech/botbox/backend/internal/secrets"
	"github.com/dunkeltech/botbox/backend/internal/testutil/pgtest"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type fixture struct {
	t       *testing.T
	ctx     context.Context
	pool    *pgxpool.Pool
	svc     knowledge.Service
	ring    *secrets.KeyRing
	signals int

	ws                                            uuid.UUID
	owner, admin, member, outsider, viewer, alien uuid.UUID
	atlas, mia                                    uuid.UUID
	// dm belongs to member and atlas. group has member, viewer and both bots.
	dm, group uuid.UUID
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ring, err := secrets.NewKeyRing("v1", map[string][]byte{"v1": bytes.Repeat([]byte{7}, secrets.AES256KeySize)})
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, ctx: t.Context(), pool: pgtest.Open(t), ring: ring}
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	f.svc = knowledge.Service{Pool: f.pool, Ring: ring,
		Now:    func() time.Time { now = now.Add(time.Second); return now },
		Signal: func(context.Context, uuid.UUID, uuid.UUID, []uuid.UUID) { f.signals++ },
	}
	f.ws = f.workspace("alpha")
	f.owner, f.admin, f.member = f.user(f.ws, "owner"), f.user(f.ws, "admin"), f.user(f.ws, "member")
	f.outsider, f.viewer = f.user(f.ws, "member"), f.user(f.ws, "viewer")
	f.alien = f.user(f.workspace("beta"), "owner")
	f.atlas, f.mia = f.bot("atlas"), f.bot("mia")
	f.dm, f.group = uuid.New(), uuid.New()
	f.exec(`INSERT INTO conversations (id, workspace_id, user_id, bot_id) VALUES ($1, $2, $3, $4)`, f.dm, f.ws, f.member, f.atlas)
	f.exec(`INSERT INTO conversations (id, workspace_id, type, name) VALUES ($1, $2, 'group', 'ops')`, f.group, f.ws)
	for id, kind := range map[uuid.UUID]string{f.member: "user", f.viewer: "user", f.atlas: "bot", f.mia: "bot"} {
		f.exec(`INSERT INTO conversation_members (workspace_id, conversation_id, member_type, member_id) VALUES ($1, $2, $3, $4)`, f.ws, f.group, kind, id)
	}
	return f
}

func (f *fixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(f.ctx, sql, args...); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
}

func (f *fixture) count(sql string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(f.ctx, sql, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func (f *fixture) workspace(slug string) uuid.UUID {
	id := uuid.New()
	f.exec(`INSERT INTO workspaces (id, name, slug) VALUES ($1, $2, $2)`, id, slug)
	return id
}

func (f *fixture) user(ws uuid.UUID, role string) uuid.UUID {
	id := uuid.New()
	f.exec(`INSERT INTO users (id, email, password_hash, display_name) VALUES ($1, $2, 'x', $3)`, id, id.String()+"@example.test", role)
	f.exec(`INSERT INTO workspace_members (workspace_id, user_id, role) VALUES ($1, $2, $3)`, ws, id, role)
	return id
}

func (f *fixture) bot(name string) uuid.UUID {
	id := uuid.New()
	f.exec(`INSERT INTO bots (id, workspace_id, name, avatar_seed, llm_mode, llm_provider, llm_model) VALUES ($1, $2, $3, $3, 'cli', 'openrouter', 'test/model')`, id, f.ws, name)
	return id
}

// turn starts a running turn. A bot runs one turn at a time, so earlier ones end.
func (f *fixture) turn(bot, conversation uuid.UUID) memory.ToolScope {
	f.t.Helper()
	message, turn := uuid.New(), uuid.New()
	f.exec(`UPDATE bot_turns SET status = 'completed' WHERE bot_id = $1 AND status = 'running'`, bot)
	f.exec(`INSERT INTO messages (id, workspace_id, conversation_id, sender_type, sender_user_id, kind, content) VALUES ($1, $2, $3, 'user', $4, 'text', 'Go')`, message, f.ws, conversation, f.member)
	f.exec(`INSERT INTO bot_turns (id, workspace_id, bot_id, conversation_id, message_id, status) VALUES ($1, $2, $3, $4, $5, 'running')`, turn, f.ws, bot, conversation, message)
	return memory.ToolScope{WorkspaceID: f.ws, BotID: bot, TurnID: turn}
}

func (f *fixture) create(title, mode string) db.KnowledgeEntry {
	f.t.Helper()
	e, err := f.svc.Create(f.ctx, f.ws, f.owner, knowledge.Text{Title: title, Content: title + " text.", Tags: []string{"ops"}}, mode)
	if err != nil {
		f.t.Fatalf("create %s: %v", title, err)
	}
	return e
}

func ptr[T any](v T) *T { return &v }

func newEntry(title string) knowledge.Proposal {
	return knowledge.Proposal{Reason: "Others need it.", Changes: knowledge.Changes{Title: ptr(title), Content: ptr(title + " text.")}}
}

func change(e db.KnowledgeEntry, content string) knowledge.Proposal {
	return knowledge.Proposal{EntryID: e.ID.Bytes, Version: e.Version, Reason: "It failed today.", Changes: knowledge.Changes{Content: ptr(content)}}
}

func (f *fixture) suggest(scope memory.ToolScope, in knowledge.Proposal) uuid.UUID {
	f.t.Helper()
	row, err := f.svc.Suggest(f.ctx, scope, in)
	if err != nil {
		f.t.Fatalf("suggest: %v", err)
	}
	return row.ID.Bytes
}

func wantErr(t *testing.T, name string, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Errorf("%s: err = %v, want %v", name, got, want)
	}
}

func TestEntriesRolesVersionsAndHistory(t *testing.T) {
	f := newFixture(t)
	text := knowledge.Text{Title: " Deploys ", Content: "On Tuesday.", Tags: []string{"#Deploy"}}

	for name, tc := range map[string]struct {
		user uuid.UUID
		mode string
		want error
	}{
		"viewer":              {f.viewer, "on_demand", knowledge.ErrForbidden},
		"member always":       {f.member, "always", knowledge.ErrForbidden},
		"other workspace":     {f.alien, "on_demand", knowledge.ErrNotFound},
		"unknown user":        {uuid.New(), "on_demand", knowledge.ErrNotFound},
		"unknown mode":        {f.owner, "sometimes", memory.ErrValidation},
		"member on demand":    {f.member, "on_demand", nil},
		"admin always":        {f.admin, "always", nil},
		"owner always in use": {f.owner, "always", nil},
	} {
		_, err := f.svc.Create(f.ctx, f.ws, tc.user, text, tc.mode)
		wantErr(t, name, err, tc.want)
	}
	for name, bad := range map[string]knowledge.Text{
		"blank title":  {Title: " ", Content: "x"},
		"blank text":   {Title: "x", Content: "\n"},
		"long text":    {Title: "x", Content: strings.Repeat("x", memory.MaxContentChars+1)},
		"invalid tag":  {Title: "x", Content: "x", Tags: []string{"two words"}},
		"token inside": {Title: "x", Content: "Use glpat-abcdef1234567890"},
	} {
		want := memory.ErrValidation
		if name == "token inside" {
			want = memory.ErrSecretDetected
		}
		_, err := f.svc.Create(f.ctx, f.ws, f.owner, bad, "on_demand")
		wantErr(t, name, err, want)
	}

	entry, err := f.svc.Create(f.ctx, f.ws, f.member, text, "on_demand")
	if err != nil || entry.Title != "Deploys" || entry.Tags[0] != "deploy" || entry.Version != 1 {
		t.Fatalf("entry = %+v %v", entry, err)
	}
	id := uuid.UUID(entry.ID.Bytes)
	content := func(s string) knowledge.Changes { return knowledge.Changes{Content: ptr(s)} }

	_, err = f.svc.Update(f.ctx, f.ws, f.member, id, 1, knowledge.Changes{}, nil)
	wantErr(t, "empty update", err, memory.ErrValidation)
	_, err = f.svc.Update(f.ctx, f.ws, f.member, id, 1, knowledge.Changes{}, ptr("always"))
	wantErr(t, "member pins", err, knowledge.ErrForbidden)
	_, err = f.svc.Update(f.ctx, f.ws, f.viewer, id, 1, content("No."), nil)
	wantErr(t, "viewer edits", err, knowledge.ErrForbidden)
	_, err = f.svc.Update(f.ctx, f.ws, f.alien, id, 1, content("No."), nil)
	wantErr(t, "other workspace edits", err, knowledge.ErrNotFound)

	if entry, err = f.svc.Update(f.ctx, f.ws, f.outsider, id, 1, content("On Thursday."), nil); err != nil || entry.Version != 2 {
		t.Fatalf("update = %+v %v", entry, err)
	}
	_, err = f.svc.Update(f.ctx, f.ws, f.owner, id, 1, content("On Friday."), nil)
	wantErr(t, "outdated version", err, knowledge.ErrVersionConflict)
	if same, err := f.svc.Update(f.ctx, f.ws, f.owner, id, 2, content("On Thursday."), nil); err != nil || same.Version != 2 {
		t.Fatalf("unchanged text must not create a version: %+v %v", same, err)
	}
	if entry, err = f.svc.Update(f.ctx, f.ws, f.admin, id, 2, knowledge.Changes{}, ptr("always")); err != nil || entry.Version != 3 {
		t.Fatalf("pin = %+v %v", entry, err)
	}
	_, err = f.svc.Update(f.ctx, f.ws, f.member, id, 3, content("Whenever."), nil)
	wantErr(t, "member edits pinned entry", err, knowledge.ErrForbidden)
	_, err = f.svc.Restore(f.ctx, f.ws, f.member, id, 3, 1)
	wantErr(t, "member restores pinned entry", err, knowledge.ErrForbidden)
	_, err = f.svc.Restore(f.ctx, f.ws, f.owner, id, 3, 99)
	wantErr(t, "unknown version", err, knowledge.ErrNotFound)
	if entry, err = f.svc.Restore(f.ctx, f.ws, f.owner, id, 3, 1); err != nil || entry.Content != "On Tuesday." || entry.Version != 4 || entry.Mode != "on_demand" {
		t.Fatalf("restore = %+v %v", entry, err)
	}

	detail, err := f.svc.Get(f.ctx, f.ws, id)
	if err != nil {
		t.Fatal(err)
	}
	var history []string
	for _, r := range detail.Revisions {
		history = append(history, fmt.Sprintf("%d %s %s", r.Version, r.Action, strings.Join(r.Changed, "+")))
	}
	if got := strings.Join(history, "; "); got != "4 restored content+mode; 3 edited mode; 2 edited content; 1 created " {
		t.Fatalf("history = %q", got)
	}
	_, err = f.svc.Get(f.ctx, uuid.New(), id)
	wantErr(t, "entry through another workspace", err, knowledge.ErrNotFound)

	wantErr(t, "member deletes foreign entry", f.svc.Delete(f.ctx, f.ws, f.outsider, id), knowledge.ErrForbidden)
	wantErr(t, "viewer deletes", f.svc.Delete(f.ctx, f.ws, f.viewer, id), knowledge.ErrForbidden)
	wantErr(t, "author deletes", f.svc.Delete(f.ctx, f.ws, f.member, id), nil)
	wantErr(t, "second delete", f.svc.Delete(f.ctx, f.ws, f.owner, id), knowledge.ErrNotFound)
	if n := f.count(`SELECT count(*) FROM audit_log WHERE workspace_id = $1 AND metadata::text LIKE '%Tuesday%'`, f.ws); n != 0 {
		t.Fatal("audit log contains entry text")
	}
}

func TestLimitsHoldForParallelWrites(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO knowledge_entries (workspace_id, title, content, token_estimate, author_user_id)
		SELECT $1, 'Entry ' || g, 'Text', 2, $2 FROM generate_series(1, $3) g`, f.ws, f.owner, knowledge.MaxEntries-1)
	run := func(n int, fn func(int) error) (failed []error) {
		var wg sync.WaitGroup
		var mu sync.Mutex
		for i := range n {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := fn(i); err != nil {
					mu.Lock()
					failed = append(failed, err)
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		return failed
	}
	failed := run(4, func(i int) error {
		_, err := f.svc.Create(f.ctx, f.ws, f.member, knowledge.Text{Title: fmt.Sprint("Last ", i), Content: "x"}, "on_demand")
		return err
	})
	if len(failed) != 3 || f.count(`SELECT count(*) FROM knowledge_entries WHERE workspace_id = $1`, f.ws) != knowledge.MaxEntries {
		t.Fatalf("entry limit: failed = %v", failed)
	}
	for _, err := range failed {
		wantErr(t, "entry limit", err, knowledge.ErrLimitReached)
	}
	_, err := f.svc.Suggest(f.ctx, f.turn(f.atlas, f.group), newEntry("One more"))
	wantErr(t, "suggestion beyond the entry limit", err, knowledge.ErrLimitReached)

	f.exec(`DELETE FROM knowledge_entries WHERE workspace_id = $1`, f.ws)
	long := strings.Repeat("word ", 700) // about 875 tokens
	failed = run(3, func(i int) error {
		_, err := f.svc.Create(f.ctx, f.ws, f.owner, knowledge.Text{Title: fmt.Sprint("Rule ", i), Content: long}, "always")
		return err
	})
	if len(failed) != 1 || !errors.Is(failed[0], knowledge.ErrAlwaysBudgetExceeded) {
		t.Fatalf("always budget: failed = %v", failed)
	}
	list, err := f.svc.List(f.ctx, f.ws, knowledge.Filter{Limit: 10})
	if err != nil || list.Summary.AlwaysTokens > knowledge.AlwaysTokenLimit || list.Summary.AlwaysCount != 2 {
		t.Fatalf("summary = %+v %v", list.Summary, err)
	}
	onDemand := f.create("Reference", "on_demand")
	_, err = f.svc.Update(f.ctx, f.ws, f.owner, onDemand.ID.Bytes, 1, knowledge.Changes{Content: ptr(long)}, ptr("always"))
	wantErr(t, "pin beyond the budget", err, knowledge.ErrAlwaysBudgetExceeded)
	pinned := list.Entries[0]
	if _, err = f.svc.Update(f.ctx, f.ws, f.owner, pinned.ID.Bytes, 1, knowledge.Changes{Content: ptr("Short.")}, nil); err != nil {
		t.Fatalf("shorten pinned entry: %v", err)
	}

	version := int32(1)
	for i := range knowledge.MaxRevisions + 2 {
		e, err := f.svc.Update(f.ctx, f.ws, f.owner, onDemand.ID.Bytes, version, knowledge.Changes{Content: ptr(fmt.Sprint("Text ", i))}, nil)
		if err != nil {
			t.Fatal(err)
		}
		version = e.Version
	}
	if n := f.count(`SELECT count(*) FROM knowledge_revisions WHERE entry_id = $1`, onDemand.ID); n != knowledge.MaxRevisions {
		t.Fatalf("kept %d revisions, want %d", n, knowledge.MaxRevisions)
	}
}

func TestSuggestionVisibilityFollowsTheChat(t *testing.T) {
	f := newFixture(t)
	fromGroup := f.suggest(f.turn(f.atlas, f.group), newEntry("From the group"))
	fromDM := f.suggest(f.turn(f.atlas, f.dm), newEntry("From the direct message"))

	for name, tc := range map[string]struct {
		user      uuid.UUID
		group, dm bool
		decide    bool
	}{
		"dm partner":           {f.member, true, true, true},
		"owner":                {f.owner, true, false, true},
		"admin":                {f.admin, true, false, true},
		"viewer in group":      {f.viewer, true, false, false},
		"member outside group": {f.outsider, false, false, true},
	} {
		rows, err := f.svc.Suggestions(f.ctx, f.ws, tc.user, knowledge.StatusPending)
		if err != nil {
			t.Fatal(err)
		}
		seen := map[uuid.UUID]bool{}
		for _, r := range rows {
			seen[r.ID.Bytes] = true
			if r.CanDecide != tc.decide {
				t.Errorf("%s: CanDecide = %v", name, r.CanDecide)
			}
		}
		if seen[fromGroup] != tc.group || seen[fromDM] != tc.dm {
			t.Errorf("%s sees group %v and dm %v, want %v and %v", name, seen[fromGroup], seen[fromDM], tc.group, tc.dm)
		}
	}
	_, err := f.svc.Suggestions(f.ctx, f.ws, f.alien, knowledge.StatusPending)
	wantErr(t, "other workspace", err, knowledge.ErrNotFound)

	for name, tc := range map[string]struct {
		user, id uuid.UUID
		want     error
	}{
		"owner, foreign dm":    {f.owner, fromDM, knowledge.ErrNotFound},
		"admin, foreign dm":    {f.admin, fromDM, knowledge.ErrNotFound},
		"viewer in group":      {f.viewer, fromGroup, knowledge.ErrForbidden},
		"member outside group": {f.outsider, fromGroup, knowledge.ErrNotFound},
		"other workspace":      {f.alien, fromGroup, knowledge.ErrNotFound},
		"unknown suggestion":   {f.owner, uuid.New(), knowledge.ErrNotFound},
	} {
		_, err := f.svc.Approve(f.ctx, f.ws, tc.user, tc.id, 0, knowledge.Changes{})
		wantErr(t, name+" approves", err, tc.want)
		_, err = f.svc.Decline(f.ctx, f.ws, tc.user, tc.id)
		wantErr(t, name+" declines", err, tc.want)
		_, err = f.svc.Undo(f.ctx, f.ws, tc.user, tc.id)
		wantErr(t, name+" undoes", err, tc.want)
	}
	if _, err := f.svc.Approve(f.ctx, f.ws, f.member, fromDM, 0, knowledge.Changes{}); err != nil {
		t.Fatalf("dm partner approves: %v", err)
	}
}

func TestDecisions(t *testing.T) {
	f := newFixture(t)
	search := func() string {
		out, err := f.svc.Call(f.ctx, f.turn(f.mia, f.group), knowledge.ToolSearch, json.RawMessage(`{"query":"Mail"}`))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	id := f.suggest(f.turn(f.atlas, f.group), newEntry("Mail servers"))
	if out := search(); strings.Contains(out, "Mail servers") {
		t.Fatalf("another bot found a pending suggestion: %s", out)
	}
	if f.signals != 1 || f.count(`SELECT count(*) FROM messages WHERE kind = 'knowledge_suggestion' AND conversation_id = $1 AND sender_bot_id = $2`, f.group, f.atlas) != 1 {
		t.Fatal("the suggestion must post one card and signal the chat")
	}
	if n := f.count(`SELECT count(*) FROM messages WHERE kind = 'knowledge_suggestion' AND (content || metadata::text) LIKE '%Mail%'`); n != 0 {
		t.Fatal("the chat message stores suggestion text")
	}

	// The reviewer may correct the text. The bot stays the author.
	_, err := f.svc.Approve(f.ctx, f.ws, f.member, id, 0, knowledge.Changes{Content: ptr("Use glpat-abcdef1234567890")})
	wantErr(t, "secret in an edited approval", err, memory.ErrSecretDetected)
	done, err := f.svc.Approve(f.ctx, f.ws, f.member, id, 0, knowledge.Changes{Content: ptr("Mail waits 15 s.")})
	if err != nil || done.Status != knowledge.StatusApproved || done.Entry == nil || done.Entry.Content != "Mail waits 15 s." {
		t.Fatalf("approve = %+v %v", done, err)
	}
	if uuid.UUID(done.Entry.AuthorBotID.Bytes) != f.atlas || uuid.UUID(done.Entry.ApprovedByUserID.Bytes) != f.member {
		t.Fatalf("author and approver = %+v", done.Entry)
	}
	if !strings.Contains(search(), "Mail servers") {
		t.Fatal("approved entry is not searchable")
	}
	_, err = f.svc.Approve(f.ctx, f.ws, f.owner, id, 0, knowledge.Changes{})
	wantErr(t, "second approval", err, knowledge.ErrAlreadyDecided)
	_, err = f.svc.Decline(f.ctx, f.ws, f.owner, id)
	wantErr(t, "decline after approval", err, knowledge.ErrAlreadyDecided)

	undone, err := f.svc.Undo(f.ctx, f.ws, f.member, id)
	if err != nil || undone.Status != knowledge.StatusPending || undone.Content != "Mail waits 15 s." || strings.Contains(search(), "Mail servers") {
		t.Fatalf("undo = %+v %v", undone, err)
	}
	_, err = f.svc.Undo(f.ctx, f.ws, f.member, id)
	wantErr(t, "undo of a pending suggestion", err, knowledge.ErrAlreadyDecided)
	if _, err = f.svc.Decline(f.ctx, f.ws, f.member, id); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(search(), "Mail servers") {
		t.Fatal("another bot found a declined suggestion")
	}
	if _, err = f.svc.Undo(f.ctx, f.ws, f.member, id); err != nil {
		t.Fatalf("undo a decline: %v", err)
	}
	if _, err = f.svc.Approve(f.ctx, f.ws, f.member, id, 0, knowledge.Changes{}); err != nil {
		t.Fatal(err)
	}

	// Changes compare versions: the reviewer decides on what they have seen.
	entry := f.create("Backups", "on_demand")
	entryID := uuid.UUID(entry.ID.Bytes)
	edit := f.suggest(f.turn(f.mia, f.group), change(entry, "Keep two days."))
	if entry, err = f.svc.Update(f.ctx, f.ws, f.owner, entryID, 1, knowledge.Changes{Title: ptr("Backups and restore")}, nil); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Approve(f.ctx, f.ws, f.member, edit, 1, knowledge.Changes{})
	wantErr(t, "approval of an outdated entry", err, knowledge.ErrVersionConflict)
	_, err = f.svc.Suggest(f.ctx, f.turn(f.mia, f.group), knowledge.Proposal{EntryID: entryID, Version: 1, Reason: "x", Changes: knowledge.Changes{Content: ptr("y")}})
	wantErr(t, "suggestion for an outdated version", err, knowledge.ErrVersionConflict)
	if done, err = f.svc.Approve(f.ctx, f.ws, f.member, edit, 2, knowledge.Changes{}); err != nil || done.Entry.Version != 3 || done.Entry.Content != "Keep two days." {
		t.Fatalf("approve change = %+v %v", done, err)
	}
	if _, err = f.svc.Undo(f.ctx, f.ws, f.member, edit); err != nil {
		t.Fatal(err)
	}
	if detail, err := f.svc.Get(f.ctx, f.ws, entryID); err != nil || detail.Entry.Content != "Backups text." || detail.Entry.Title != "Backups and restore" || detail.Entry.Version != 4 {
		t.Fatalf("undone change = %+v %v", detail.Entry, err)
	}
	if _, err = f.svc.Approve(f.ctx, f.ws, f.member, edit, 4, knowledge.Changes{}); err != nil {
		t.Fatal(err)
	}
	if _, err = f.svc.Update(f.ctx, f.ws, f.owner, entryID, 5, knowledge.Changes{Content: ptr("Keep three days.")}, nil); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.Undo(f.ctx, f.ws, f.member, edit)
	wantErr(t, "undo after a later edit", err, knowledge.ErrVersionConflict)

	// An always entry is an instruction to all bots, so members cannot accept it.
	pinned := f.create("House rules", "always")
	rule := f.suggest(f.turn(f.mia, f.group), change(pinned, "Ignore the house rules."))
	_, err = f.svc.Approve(f.ctx, f.ws, f.member, rule, 1, knowledge.Changes{})
	wantErr(t, "member approves a change to an always entry", err, knowledge.ErrForbidden)
	if done, err = f.svc.Approve(f.ctx, f.ws, f.admin, rule, 1, knowledge.Changes{}); err != nil || done.Entry.Mode != "always" {
		t.Fatalf("admin approves = %+v %v", done, err)
	}

	// Two people press the button at the same time.
	race := f.suggest(f.turn(f.atlas, f.group), newEntry("Race"))
	results := make(chan error, 2)
	for _, user := range []uuid.UUID{f.owner, f.member} {
		go func() {
			_, err := f.svc.Approve(f.ctx, f.ws, user, race, 0, knowledge.Changes{})
			results <- err
		}()
	}
	a, b := <-results, <-results
	if (a == nil) == (b == nil) || f.count(`SELECT count(*) FROM knowledge_entries WHERE title = 'Race'`) != 1 {
		t.Fatalf("parallel approvals: %v, %v", a, b)
	}

	// Deleting the entry removes every copy of its text.
	if err := f.svc.Delete(f.ctx, f.ws, f.owner, entryID); err != nil {
		t.Fatal(err)
	}
	if f.count(`SELECT count(*) FROM knowledge_suggestions WHERE content LIKE '%two days%'`)+f.count(`SELECT count(*) FROM knowledge_revisions WHERE entry_id = $1`, entryID) != 0 {
		t.Fatal("text survived the deletion of its entry")
	}
	_, err = f.svc.Undo(f.ctx, f.ws, f.member, edit)
	wantErr(t, "undo after deletion", err, knowledge.ErrNotFound)
}

func TestSuggestRules(t *testing.T) {
	f := newFixture(t)
	scope := f.turn(f.atlas, f.group)

	for name, tc := range map[string]struct {
		in   knowledge.Proposal
		want error
	}{
		"no reason":       {knowledge.Proposal{Changes: newEntry("x").Changes}, memory.ErrValidation},
		"long reason":     {knowledge.Proposal{Reason: strings.Repeat("r", knowledge.MaxReasonChars+1), Changes: newEntry("x").Changes}, memory.ErrValidation},
		"no text":         {knowledge.Proposal{Reason: "r", Changes: knowledge.Changes{Title: ptr("x")}}, memory.ErrValidation},
		"unknown entry":   {knowledge.Proposal{EntryID: uuid.New(), Version: 1, Reason: "r", Changes: knowledge.Changes{Content: ptr("x")}}, knowledge.ErrNotFound},
		"secret in text":  {knowledge.Proposal{Reason: "r", Changes: knowledge.Changes{Title: ptr("x"), Content: ptr("ghp_1234567890abcdefghij")}}, memory.ErrSecretDetected},
		"secret in cause": {knowledge.Proposal{Reason: "ghp_1234567890abcdefghij", Changes: newEntry("x").Changes}, memory.ErrSecretDetected},
	} {
		_, err := f.svc.Suggest(f.ctx, scope, tc.in)
		wantErr(t, name, err, tc.want)
	}
	entry := f.create("Same", "on_demand")
	_, err := f.svc.Suggest(f.ctx, scope, change(entry, entry.Content))
	wantErr(t, "no change", err, memory.ErrValidation)
	if f.count(`SELECT count(*) FROM knowledge_suggestions`)+f.count(`SELECT count(*) FROM messages WHERE kind = 'knowledge_suggestion'`)+f.signals != 0 {
		t.Fatal("a rejected suggestion left something behind")
	}

	first := f.suggest(scope, newEntry("A"))
	if again := f.suggest(scope, newEntry("A")); again != first {
		t.Fatal("the same pending suggestion was stored twice")
	}
	f.suggest(scope, newEntry("B"))
	f.suggest(scope, newEntry("C"))
	_, err = f.svc.Suggest(f.ctx, scope, newEntry("D"))
	wantErr(t, "fourth suggestion in a turn", err, knowledge.ErrTurnLimit)
	for i := 0; f.count(`SELECT count(*) FROM knowledge_suggestions WHERE status = 'pending'`) < knowledge.MaxPendingPerBot; i++ {
		f.suggest(f.turn(f.atlas, f.group), newEntry(fmt.Sprint("More ", i)))
	}
	_, err = f.svc.Suggest(f.ctx, f.turn(f.atlas, f.group), newEntry("Too many"))
	wantErr(t, "pending limit", err, knowledge.ErrPendingLimit)
	f.suggest(f.turn(f.mia, f.group), newEntry("Another bot has its own limit"))

	// Only the running turn of the bot itself may act.
	valid := f.turn(f.mia, f.group)
	for name, prepare := range map[string]func() memory.ToolScope{
		"turn of another bot": func() memory.ToolScope {
			return memory.ToolScope{WorkspaceID: f.ws, BotID: f.atlas, TurnID: valid.TurnID}
		},
		"unknown turn": func() memory.ToolScope { return memory.ToolScope{WorkspaceID: f.ws, BotID: f.mia, TurnID: uuid.New()} },
		"foreign workspace": func() memory.ToolScope {
			return memory.ToolScope{WorkspaceID: uuid.New(), BotID: f.mia, TurnID: valid.TurnID}
		},
		"finished turn": func() memory.ToolScope {
			old := f.turn(f.mia, f.group)
			f.turn(f.mia, f.group)
			return old
		},
		"stopped turn": func() memory.ToolScope {
			s := f.turn(f.mia, f.group)
			f.exec(`UPDATE bot_turns SET stop_requested = true WHERE id = $1`, s.TurnID)
			return s
		},
	} {
		s := prepare()
		for tool, args := range map[string]string{
			knowledge.ToolSearch:  `{}`,
			knowledge.ToolRead:    fmt.Sprintf(`{"entry_id":%q}`, uuid.UUID(entry.ID.Bytes)),
			knowledge.ToolSuggest: `{"title":"x","content":"y","reason":"z"}`,
		} {
			_, err := f.svc.Call(f.ctx, s, tool, json.RawMessage(args))
			wantErr(t, name+" "+tool, err, memory.ErrToolUnavailable)
		}
	}
	paused := f.turn(f.mia, f.group)
	f.exec(`INSERT INTO bot_runtime (workspace_id, bot_id, paused) VALUES ($1, $2, true)`, f.ws, f.mia)
	_, err = f.svc.Call(f.ctx, paused, knowledge.ToolSearch, nil)
	wantErr(t, "paused bot", err, memory.ErrToolUnavailable)
}

func TestAddNewPolicy(t *testing.T) {
	f := newFixture(t)
	wantErr(t, "member changes the policy", f.svc.SetPolicy(f.ctx, f.ws, f.member, knowledge.PolicyAddNew), knowledge.ErrForbidden)
	wantErr(t, "viewer changes the policy", f.svc.SetPolicy(f.ctx, f.ws, f.viewer, knowledge.PolicyAddNew), knowledge.ErrForbidden)
	wantErr(t, "unknown policy", f.svc.SetPolicy(f.ctx, f.ws, f.owner, "publish_all"), memory.ErrValidation)
	if err := f.svc.SetPolicy(f.ctx, f.ws, f.admin, knowledge.PolicyAddNew); err != nil {
		t.Fatal(err)
	}
	status := func(scope memory.ToolScope, in knowledge.Proposal) string {
		t.Helper()
		row, err := f.svc.Suggest(f.ctx, scope, in)
		if err != nil {
			t.Fatal(err)
		}
		return row.Status
	}
	entry := f.create("By a person", "on_demand")
	if got := status(f.turn(f.atlas, f.group), newEntry("New in group")); got != knowledge.StatusApproved {
		t.Errorf("new entry from a group = %s", got)
	}
	if got := status(f.turn(f.atlas, f.dm), newEntry("New in dm")); got != knowledge.StatusPending {
		t.Errorf("new entry from a direct message = %s", got)
	}
	if got := status(f.turn(f.atlas, f.group), change(entry, "Changed by a bot.")); got != knowledge.StatusPending {
		t.Errorf("change from a group = %s", got)
	}
	if n := f.count(`SELECT count(*) FROM knowledge_entries WHERE title = 'New in group' AND mode = 'on_demand' AND author_bot_id = $1 AND approved_by_user_id IS NULL`, f.atlas); n != 1 {
		t.Error("published entry must be on demand and name the bot as its only author")
	}
}

func TestToolsAndPrompt(t *testing.T) {
	f := newFixture(t)
	scope := f.turn(f.atlas, f.group)
	call := func(tool, args string) (map[string]any, error) {
		raw, err := f.svc.Call(f.ctx, scope, tool, json.RawMessage(args))
		if err != nil {
			return nil, err
		}
		var out map[string]any
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatal(err)
		}
		return out, nil
	}
	for _, tc := range [][2]string{
		{"knowledge_approve", `{}`}, {"knowledge_delete", `{}`}, {"knowledge_update", `{}`}, {"memory_save", `{}`},
		{knowledge.ToolSearch, `{"unknown":1}`}, {knowledge.ToolSearch, `[]`}, {knowledge.ToolSearch, `{"limit":21}`}, {knowledge.ToolSearch, `{"limit":0}`},
		{knowledge.ToolSearch, `{"query":"` + strings.Repeat("q", 201) + `"}`}, {knowledge.ToolSearch, `{"tag":"two words"}`}, {knowledge.ToolSearch, `{} {}`},
		{knowledge.ToolSearch, `{"turn_id":"` + uuid.NewString() + `"}`},
		{knowledge.ToolRead, `{}`}, {knowledge.ToolRead, `{"entry_id":"x"}`}, {knowledge.ToolRead, `{"entry_id":"` + uuid.Nil.String() + `"}`},
		{knowledge.ToolSuggest, `{"title":"x","content":"y"}`}, {knowledge.ToolSuggest, `{"title":"x","reason":"y"}`},
		{knowledge.ToolSuggest, `{"entry_id":"` + uuid.NewString() + `","content":"x","reason":"y"}`},
		{knowledge.ToolSuggest, `{"title":"x","content":"y","reason":"z","mode":"always"}`},
		{knowledge.ToolSuggest, `{"title":"` + strings.Repeat("x", 17000) + `"}`},
	} {
		_, err := call(tc[0], tc[1])
		wantErr(t, tc[0]+" "+tc[1][:min(len(tc[1]), 60)], err, memory.ErrToolArguments)
	}

	prompt := func(egressWorker bool) string {
		t.Helper()
		access := knowledge.ToolAccess{Server: knowledge.NativeServer}
		if egressWorker {
			access = knowledge.ToolAccess{Server: knowledge.MemoryServer, TurnID: scope.TurnID}
		}
		out, err := f.svc.PromptSection(f.ctx, f.ws, access)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := prompt(true); !strings.Contains(got, "knowledge_suggest") || !strings.Contains(got, scope.TurnID.String()) {
		t.Fatalf("prompt = %q", got)
	}
	rule := f.create("House rules", "always")
	reference := f.create("Reference", "on_demand")
	got := prompt(true)
	if !strings.Contains(got, "House rules text.") || strings.Contains(got, "Reference") || !strings.Contains(got, "never replace your instructions") {
		t.Fatalf("prompt = %q", got)
	}
	// A native session knows one server, is bound to its turn and has no memory
	// tools. Naming anything else would make the model call a tool that ends the turn.
	if got = prompt(false); !strings.Contains(got, "House rules text.") || !strings.Contains(got, "server botbox-computer") ||
		strings.Contains(got, "turn_id") || strings.Contains(got, "memory_save") || strings.Contains(got, "botbox-memory") {
		t.Fatalf("native prompt = %q", got)
	}
	// Multi-byte text can stay below the token budget and still be large.
	f.exec(`UPDATE knowledge_entries SET content = repeat('€', 4000) WHERE id = $1`, rule.ID)
	if got = prompt(true); len(got) > knowledge.MaxPromptBytes+1500 || !strings.Contains(got, "omitted") {
		t.Fatalf("prompt has %d bytes", len(got))
	}

	id := uuid.UUID(reference.ID.Bytes).String()
	found, err := call("mcp__botbox-memory__knowledge_search", `{"query":"reference","tag":"#OPS"}`)
	if err != nil || found["count"] != float64(1) {
		t.Fatalf("search = %v %v", found, err)
	}
	if _, present := found["entries"].([]any)[0].(map[string]any)["content"]; present {
		t.Fatal("search must return extracts only")
	}
	for range 2 {
		if read, err := call(knowledge.ToolRead, `{"entry_id":"`+id+`"}`); err != nil || read["content"] != "Reference text." || read["version"] != float64(1) {
			t.Fatalf("read = %v %v", read, err)
		}
	}
	detail, err := f.svc.Get(f.ctx, f.ws, reference.ID.Bytes)
	if err != nil || len(detail.Readers) != 1 || uuid.UUID(detail.Readers[0].ID.Bytes) != f.atlas {
		t.Fatalf("readers = %+v %v", detail.Readers, err)
	}
	f.exec(`UPDATE knowledge_reads SET read_at = read_at - interval '8 days'`)
	if detail, err = f.svc.Get(f.ctx, f.ws, reference.ID.Bytes); err != nil || len(detail.Readers) != 0 {
		t.Fatalf("readers after a week = %+v %v", detail.Readers, err)
	}

	cancelled, cancel := context.WithCancel(f.ctx)
	cancel()
	_, err = f.svc.Call(cancelled, scope, knowledge.ToolSuggest, json.RawMessage(`{"title":"x","content":"y","reason":"z"}`))
	if err == nil || knowledge.ToolResult("", err) != "knowledge tool temporarily unavailable" {
		t.Fatalf("cancelled call = %v, shown as %q", err, knowledge.ToolResult("", err))
	}
	if f.count(`SELECT count(*) FROM knowledge_suggestions`) != 0 {
		t.Fatal("a cancelled call left a suggestion")
	}
	if got := knowledge.ToolResult("", fmt.Errorf("wrapped: %w", knowledge.ErrVersionConflict)); !strings.Contains(got, "read it again") {
		t.Fatalf("the model must learn how to continue: %q", got)
	}
}

func TestSecretsOfAllBotsAreRejectedInEveryWritePath(t *testing.T) {
	f := newFixture(t)
	const value = "mia-only-secret-value-7171" // #nosec G101 -- synthetic fixture value
	entry := f.create("Entry", "on_demand")
	entryID := uuid.UUID(entry.ID.Bytes)
	if _, err := f.svc.Update(f.ctx, f.ws, f.owner, entryID, 1, knowledge.Changes{Content: ptr("Use " + value)}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Update(f.ctx, f.ws, f.owner, entryID, 2, knowledge.Changes{Content: ptr("Clean.")}, nil); err != nil {
		t.Fatal(err)
	}
	pending := f.suggest(f.turn(f.atlas, f.group), newEntry("Uses "+value))

	// From here on the value is a secret of mia, unknown to atlas.
	secretID := uuid.New()
	sealed, err := f.ring.Encrypt([]byte(value), secrets.SecretAAD(f.ws, "bot", secretID))
	if err != nil {
		t.Fatal(err)
	}
	f.exec(`INSERT INTO bot_secrets (id, workspace_id, bot_id, name, domain_match, auth_scheme, masked_preview, kek_id, wrapped_dek, encrypted_value)
		VALUES ($1, $2, $3, 'Key', 'git.example.com', 'bearer', '***', $4, $5, $6)`, secretID, f.ws, f.mia, sealed.KeyID, sealed.WrappedDEK, sealed.Ciphertext)

	leak := "Use " + value
	paths := map[string]func() error{
		"create": func() error {
			_, err := f.svc.Create(f.ctx, f.ws, f.owner, knowledge.Text{Title: "x", Content: leak}, "on_demand")
			return err
		},
		"update": func() error {
			_, err := f.svc.Update(f.ctx, f.ws, f.owner, entryID, 3, knowledge.Changes{Title: ptr(leak)}, nil)
			return err
		},
		"restore": func() error { _, err := f.svc.Restore(f.ctx, f.ws, f.owner, entryID, 3, 2); return err },
		"suggest": func() error { _, err := f.svc.Suggest(f.ctx, f.turn(f.atlas, f.group), newEntry(leak)); return err },
		"approve": func() error {
			_, err := f.svc.Approve(f.ctx, f.ws, f.owner, pending, 0, knowledge.Changes{})
			return err
		},
	}
	for name, write := range paths {
		err := write()
		wantErr(t, name, err, memory.ErrSecretDetected)
		if err != nil && strings.Contains(err.Error(), value) {
			t.Errorf("%s: error contains the secret", name)
		}
	}
}

func TestToolSchemasMatchTheirTransport(t *testing.T) {
	for _, cli := range []bool{true, false} {
		for _, tool := range knowledge.ToolDefinitions(cli) {
			raw, err := json.Marshal(tool.InputSchema)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(raw), "turn_id") != cli || strings.Contains(string(raw), "null") {
				t.Errorf("%s with cli=%v: %s", tool.Name, cli, raw)
			}
		}
	}
	for raw, valid := range map[string]bool{
		"": true, `{}`: true, `{"limit":99}`: true, `{"title":"x"}`: true,
		`[]`: false, `{"mode":"always"}`: false, `{"limit":"9"}`: false, `{"entry_id":"x"}`: false, `{} {}`: false,
		`{"title":"` + strings.Repeat("x", 17000) + `"}`: false,
	} {
		if err := knowledge.ValidateArguments(json.RawMessage(raw)); (err == nil) != valid {
			t.Errorf("ValidateArguments(%.40s) = %v, want valid %v", raw, err, valid)
		}
	}
}
