// SPDX-License-Identifier: AGPL-3.0-only

package api_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/chatattachments"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	apigen "github.com/dunkeltech/botbox/backend/internal/gen/api"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func makeAttachmentPNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, c)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func makeAttachmentJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(1, 1, color.RGBA{R: 180, G: 60, B: 20, A: 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("encode jpeg: %v", err)
	}
	return buf.Bytes()
}

func uploadMultipartAttachment(t *testing.T, h *testHarness, target, bearer, fieldName, filename string, payload []byte) apiResponse {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if fieldName != "" {
		part, err := writer.CreateFormFile(fieldName, filename)
		if err != nil {
			t.Fatalf("CreateFormFile: %v", err)
		}
		if _, err := part.Write(payload); err != nil {
			t.Fatalf("write part: %v", err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close writer: %v", err)
	}

	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, target, &body)
	req.RemoteAddr = "127.0.0.1:42424"
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("X-BotBox-CSRF", "1")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}

	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	res := rec.Result()
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read upload body: %v", err)
	}
	return apiResponse{
		status:  res.StatusCode,
		body:    raw,
		headers: res.Header,
		cookies: res.Cookies(),
	}
}

func TestChatAttachmentsHumanFlowsAndSecurity(t *testing.T) {
	t.Parallel()
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue, chatLimit: 100})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Alex", "Acme", "acme")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()

	member, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "member@example.com", "member", "Mia", "CorrectHorse123!")
	viewer, _ := h.inviteAndAcceptNewUser(owner.AccessToken, ws, "viewer@example.com", "viewer", "Vic", "CorrectHorse123!")

	var otherWS apigen.WorkspaceSummary
	h.request(http.MethodPost, "/api/workspaces", map[string]string{"name": "Other", "slug": "other"}, owner.AccessToken, nil, true).decode(t, &otherWS)
	eve, _ := h.inviteAndAcceptNewUser(owner.AccessToken, otherWS.Id, "eve@other.com", "owner", "Eve", "CorrectHorse123!")

	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-att")
	var dm apigen.ChatConversation
	h.request(http.MethodPost, base+"/bots/"+atlas.Id.String()+"/dm", nil, owner.AccessToken, nil, true).decode(t, &dm)

	group := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Team", lead: atlas.Id, turnLimit: 10,
		members: []any{groupBot(atlas.Id, ""), groupUser(member.User.Id, ""), groupUser(viewer.User.Id, "")},
	})

	dmAttachURL := base + "/conversations/" + dm.Id.String() + "/attachments"
	dmMsgURL := base + "/conversations/" + dm.Id.String() + "/messages"
	groupAttachURL := base + "/groups/" + group.Id.String() + "/attachments"
	groupMsgURL := base + "/groups/" + group.Id.String() + "/messages"

	pngBytes := makeAttachmentPNG(t, 8, 8, color.RGBA{R: 12, G: 140, B: 220, A: 255})
	jpegBytes := makeAttachmentJPEG(t)

	// Upload authorization & cross-workspace isolation.
	if r := uploadMultipartAttachment(t, h, groupAttachURL, "", "file", "a.png", pngBytes); r.status != http.StatusUnauthorized {
		t.Fatalf("unauth upload=%d", r.status)
	}
	if r := uploadMultipartAttachment(t, h, groupAttachURL, viewer.AccessToken, "file", "a.png", pngBytes); r.status != http.StatusForbidden {
		t.Fatalf("viewer group upload=%d want 403", r.status)
	}
	if r := uploadMultipartAttachment(t, h, "/api/workspaces/"+otherWS.Id.String()+"/groups/"+group.Id.String()+"/attachments", eve.AccessToken, "file", "a.png", pngBytes); r.status != http.StatusNotFound {
		t.Fatalf("cross-workspace upload=%d want 404", r.status)
	}
	if r := uploadMultipartAttachment(t, h, dmAttachURL, member.AccessToken, "file", "a.png", pngBytes); r.status != http.StatusNotFound {
		t.Fatalf("foreign DM upload=%d want 404", r.status)
	}

	// Content & size validation.
	for _, tc := range []struct {
		name, field, file string
		data              []byte
		want              int
	}{
		{"missing field", "other", "a.png", pngBytes, http.StatusBadRequest},
		{"svg", "file", "evil.svg", []byte("<svg></svg>"), http.StatusBadRequest},
		{"html", "file", "evil.png", []byte("<html><body>hi</body></html>"), http.StatusBadRequest},
		{"corrupt png", "file", "bad.png", []byte("\x89PNG\r\n\x1a\ncorrupted"), http.StatusBadRequest},
		{"over 5 MiB", "file", "big.png", bytes.Repeat([]byte{0x89}, chatattachments.MaxAttachmentBytes+10), http.StatusRequestEntityTooLarge},
	} {
		r := uploadMultipartAttachment(t, h, dmAttachURL, owner.AccessToken, tc.field, tc.file, tc.data)
		if r.status != tc.want {
			t.Fatalf("%s upload=%d want %d body=%s", tc.name, r.status, tc.want, r.body)
		}
	}

	// Owner uploads 2 drafts in DM and 1 draft in group; member uploads 1 draft in group.
	var dmDraft1, dmDraft2, ownerGroupDraft, memberGroupDraft apigen.ChatAttachment
	r := uploadMultipartAttachment(t, h, dmAttachURL, owner.AccessToken, "file", "../chart.png", pngBytes)
	if r.status != http.StatusCreated {
		t.Fatalf("dm draft 1=%d %s", r.status, r.body)
	}
	r.decode(t, &dmDraft1)
	if dmDraft1.Filename != "chart.png" || string(dmDraft1.MimeType) != "image/png" || dmDraft1.Width != 8 || dmDraft1.Height != 8 {
		t.Fatalf("unexpected draft metadata: %+v", dmDraft1)
	}

	r = uploadMultipartAttachment(t, h, dmAttachURL, owner.AccessToken, "file", "photo.jpg", jpegBytes)
	if r.status != http.StatusCreated {
		t.Fatalf("dm draft 2=%d %s", r.status, r.body)
	}
	r.decode(t, &dmDraft2)

	r = uploadMultipartAttachment(t, h, groupAttachURL, owner.AccessToken, "file", "team.png", pngBytes)
	if r.status != http.StatusCreated {
		t.Fatalf("group owner draft=%d %s", r.status, r.body)
	}
	r.decode(t, &ownerGroupDraft)

	r = uploadMultipartAttachment(t, h, groupAttachURL, member.AccessToken, "file", "member.png", pngBytes)
	if r.status != http.StatusCreated {
		t.Fatalf("group member draft=%d %s", r.status, r.body)
	}
	r.decode(t, &memberGroupDraft)

	// Security headers on owner GET of unattached draft + hidden from others until attached.
	draftGet := h.request(http.MethodGet, groupAttachURL+"/"+ownerGroupDraft.Id.String(), nil, owner.AccessToken, nil, false)
	if draftGet.status != http.StatusOK || !bytes.Equal(draftGet.body, pngBytes) {
		t.Fatalf("owner GET draft status=%d len=%d", draftGet.status, len(draftGet.body))
	}
	if draftGet.headers.Get("Content-Type") != "image/png" ||
		draftGet.headers.Get("X-Content-Type-Options") != "nosniff" ||
		draftGet.headers.Get("Content-Security-Policy") != "default-src 'none'; sandbox" ||
		draftGet.headers.Get("Cache-Control") != "private, max-age=3600, immutable" {
		t.Fatalf("unexpected security headers: %+v", draftGet.headers)
	}
	if otherGet := h.request(http.MethodGet, groupAttachURL+"/"+ownerGroupDraft.Id.String(), nil, member.AccessToken, nil, false); otherGet.status != http.StatusNotFound {
		t.Fatalf("member GET owner unattached draft=%d want 404", otherGet.status)
	}
	if foreignDel := h.request(http.MethodDelete, groupAttachURL+"/"+ownerGroupDraft.Id.String(), nil, member.AccessToken, nil, true); foreignDel.status != http.StatusNotFound {
		t.Fatalf("member DELETE owner draft=%d want 404", foreignDel.status)
	}

	// Owner deletes dmDraft2 and cannot re-fetch or attach it.
	if del := h.request(http.MethodDelete, dmAttachURL+"/"+dmDraft2.Id.String(), nil, owner.AccessToken, nil, true); del.status != http.StatusNoContent {
		t.Fatalf("delete draft=%d want 204", del.status)
	}
	if gone := h.request(http.MethodGet, dmAttachURL+"/"+dmDraft2.Id.String(), nil, owner.AccessToken, nil, false); gone.status != http.StatusNotFound {
		t.Fatalf("deleted draft GET=%d want 404", gone.status)
	}

	// Negative message sends (empty+0, >4, duplicate, foreign draft, other conversation draft -> rollback).
	for _, tc := range []struct {
		name, url, token string
		body             map[string]any
		want             int
	}{
		{"empty text and 0 attachments", dmMsgURL, owner.AccessToken, map[string]any{"id": uuid.New(), "content": "   "}, http.StatusBadRequest},
		{"five attachments", dmMsgURL, owner.AccessToken, map[string]any{"id": uuid.New(), "content": "5", "attachmentIds": []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()}}, http.StatusBadRequest},
		{"duplicate attachment ID", dmMsgURL, owner.AccessToken, map[string]any{"id": uuid.New(), "content": "dup", "attachmentIds": []uuid.UUID{dmDraft1.Id, dmDraft1.Id}}, http.StatusBadRequest},
		{"deleted draft", dmMsgURL, owner.AccessToken, map[string]any{"id": uuid.New(), "content": "deleted", "attachmentIds": []uuid.UUID{dmDraft2.Id}}, http.StatusBadRequest},
		{"foreign user draft in group", groupMsgURL, owner.AccessToken, map[string]any{"id": uuid.New(), "content": "steal", "attachmentIds": []uuid.UUID{memberGroupDraft.Id}}, http.StatusBadRequest},
		{"cross conversation draft", groupMsgURL, owner.AccessToken, map[string]any{"id": uuid.New(), "content": "wrong conv", "attachmentIds": []uuid.UUID{dmDraft1.Id}}, http.StatusBadRequest},
	} {
		resp := h.request(http.MethodPost, tc.url, tc.body, tc.token, nil, true)
		if resp.status != tc.want {
			t.Fatalf("%s status=%d want %d body=%s", tc.name, resp.status, tc.want, resp.body)
		}
	}
	// Verify failed TX did NOT leave an orphaned message row in group history.
	if hist := groupHistory(t, h, base, owner.AccessToken, group.Id); len(hist.Messages) != 0 {
		t.Fatalf("failed attachment TX left messages in group: %+v", hist.Messages)
	}

	// Send image-only DM message + verify idempotency replay (202) and conflict (409).
	dmMsgID := uuid.New()
	dmSend := h.request(http.MethodPost, dmMsgURL, map[string]any{
		"id": dmMsgID, "content": "", "attachmentIds": []uuid.UUID{dmDraft1.Id},
	}, owner.AccessToken, nil, true)
	if dmSend.status != http.StatusAccepted {
		t.Fatalf("DM image-only send=%d %s", dmSend.status, dmSend.body)
	}
	var sentDM apigen.ChatMessage
	dmSend.decode(t, &sentDM)
	if sentDM.Attachments == nil || len(*sentDM.Attachments) != 1 || (*sentDM.Attachments)[0].Id != dmDraft1.Id {
		t.Fatalf("DM send attachments mismatch: %+v", sentDM)
	}
	if replay := h.request(http.MethodPost, dmMsgURL, map[string]any{
		"id": dmMsgID, "content": "", "attachmentIds": []uuid.UUID{dmDraft1.Id},
	}, owner.AccessToken, nil, true); replay.status != http.StatusAccepted {
		t.Fatalf("idempotent replay=%d %s", replay.status, replay.body)
	}
	if conflict := h.request(http.MethodPost, dmMsgURL, map[string]any{
		"id": dmMsgID, "content": "", "attachmentIds": []uuid.UUID{uuid.New()},
	}, owner.AccessToken, nil, true); conflict.status != http.StatusConflict {
		t.Fatalf("idempotency attachment conflict=%d want 409", conflict.status)
	}

	// Cannot DELETE already-attached draft.
	if delAttached := h.request(http.MethodDelete, dmAttachURL+"/"+dmDraft1.Id.String(), nil, owner.AccessToken, nil, true); delAttached.status != http.StatusNotFound {
		t.Fatalf("delete attached draft=%d want 404", delAttached.status)
	}

	// Send group message with ownerGroupDraft; viewer can now GET attached image and GET messages has metadata only.
	grpMsgID := uuid.New()
	if grpSend := h.request(http.MethodPost, groupMsgURL, map[string]any{
		"id": grpMsgID, "content": "@Atlas inspect", "attachmentIds": []uuid.UUID{ownerGroupDraft.Id},
	}, owner.AccessToken, nil, true); grpSend.status != http.StatusAccepted {
		t.Fatalf("group send=%d %s", grpSend.status, grpSend.body)
	}
	if viewerGet := h.request(http.MethodGet, groupAttachURL+"/"+ownerGroupDraft.Id.String(), nil, viewer.AccessToken, nil, false); viewerGet.status != http.StatusOK || !bytes.Equal(viewerGet.body, pngBytes) {
		t.Fatalf("viewer GET attached group image=%d", viewerGet.status)
	}
	grpHistRaw := h.request(http.MethodGet, groupMsgURL, nil, viewer.AccessToken, nil, false)
	if grpHistRaw.status != http.StatusOK || strings.Contains(string(grpHistRaw.body), "iVBORw0") {
		t.Fatalf("group messages must omit base64 data: status=%d body=%s", grpHistRaw.status, grpHistRaw.body)
	}

	// Thread reply with image attachment.
	threadDraftResp := uploadMultipartAttachment(t, h, groupAttachURL, member.AccessToken, "file", "thread.png", pngBytes)
	var threadDraft apigen.ChatAttachment
	threadDraftResp.decode(t, &threadDraft)
	if tr := h.request(http.MethodPost, groupMsgURL, map[string]any{
		"id": uuid.New(), "threadRootId": grpMsgID, "content": "", "attachmentIds": []uuid.UUID{threadDraft.Id},
	}, member.AccessToken, nil, true); tr.status != http.StatusAccepted {
		t.Fatalf("thread image reply=%d %s", tr.status, tr.body)
	}
	var threadHist apigen.ChatHistory
	h.request(http.MethodGet, groupMsgURL+"?thread="+grpMsgID.String(), nil, viewer.AccessToken, nil, false).decode(t, &threadHist)
	if len(threadHist.Messages) != 1 || threadHist.Messages[0].Attachments == nil || len(*threadHist.Messages[0].Attachments) != 1 {
		t.Fatalf("thread history missing attachment: %+v", threadHist)
	}

	// Verify Worker loads session.TurnAttachments for DM & Group turns.
	var dmGotBytes, grpGotBytes [][]byte
	worker := &engine.Worker{
		Pool: h.pool,
		Now:  h.clock.Now,
		Execute: func(_ context.Context, s engine.Session, emit func(engine.Event) error) error {
			for _, att := range s.TurnAttachments {
				if s.ConversationID == dm.Id {
					dmGotBytes = append(dmGotBytes, att.Data)
				} else {
					grpGotBytes = append(grpGotBytes, att.Data)
				}
			}
			return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "analyzed"})
		},
	}
	for _, job := range queue.jobs {
		if err := worker.Process(context.Background(), job); err != nil {
			t.Fatalf("worker process: %v", err)
		}
	}
	if len(dmGotBytes) != 1 || !bytes.Equal(dmGotBytes[0], pngBytes) || len(grpGotBytes) != 1 || !bytes.Equal(grpGotBytes[0], pngBytes) {
		t.Fatalf("worker missed TurnAttachments: dm=%d grp=%d", len(dmGotBytes), len(grpGotBytes))
	}
}

func TestChatAttachmentsBotStageWorkerLifecycleAndHandoff(t *testing.T) {
	t.Parallel()
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue, chatLimit: 100})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Alex", "Acme", "acme")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()

	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-botatt")
	nova := createPiBot(t, h, base, owner.AccessToken, "Nova", "nova-botatt")
	group := createGroup(t, h, base, owner.AccessToken, groupSettings{
		name: "Relay", lead: atlas.Id, botTalk: true, turnLimit: 10,
		members: []any{groupBot(atlas.Id, ""), groupBot(nova.Id, "")},
	})
	var dm apigen.ChatConversation
	h.request(http.MethodPost, base+"/bots/"+atlas.Id.String()+"/dm", nil, owner.AccessToken, nil, true).decode(t, &dm)

	pngBytes := makeAttachmentPNG(t, 10, 10, color.RGBA{R: 25, G: 200, B: 80, A: 255})

	// 1. Failed turn & interrupted turn clean up staged bot attachments even if partial text streamed.
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"failed turn", errors.New("boom")},
		{"canceled turn", context.Canceled},
	} {
		queue.jobs = nil
		if r := h.request(http.MethodPost, base+"/conversations/"+dm.Id.String()+"/messages", map[string]any{
			"id": uuid.New(), "content": tc.name,
		}, owner.AccessToken, nil, true); r.status != http.StatusAccepted {
			t.Fatalf("%s send=%d", tc.name, r.status)
		}
		var stagedID uuid.UUID
		w := &engine.Worker{
			Pool: h.pool,
			Now:  h.clock.Now,
			Execute: func(ctx context.Context, s engine.Session, emit func(engine.Event) error) error {
				staged, err := chatattachments.StageBotTurnAttachment(ctx, h.pool, s.WorkspaceID, s.BotID, s.TurnID, "plot.png", pngBytes)
				if err != nil {
					return err
				}
				stagedID = staged.AttachmentID
				_ = emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "partial reply"})
				return tc.err
			},
		}
		_ = w.Process(context.Background(), queue.jobs[0])
		if _, err := h.queries.GetChatAttachment(context.Background(), db.GetChatAttachmentParams{
			WorkspaceID: pgUUID(ws), ConversationID: pgUUID(dm.Id), ID: pgUUID(stagedID),
		}); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("%s left orphaned attachment %s err=%v", tc.name, stagedID, err)
		}
	}

	// 2. Completed image-only bot reply + 5th image rejection in DM.
	queue.jobs = nil
	if r := h.request(http.MethodPost, base+"/conversations/"+dm.Id.String()+"/messages", map[string]any{
		"id": uuid.New(), "content": "render chart",
	}, owner.AccessToken, nil, true); r.status != http.StatusAccepted {
		t.Fatalf("send=%d", r.status)
	}
	var fifthErr error
	var botImgID uuid.UUID
	wImageOnly := &engine.Worker{
		Pool: h.pool,
		Now:  h.clock.Now,
		Execute: func(ctx context.Context, s engine.Session, _ func(engine.Event) error) error {
			for i := range 4 {
				staged, err := chatattachments.StageBotTurnAttachment(ctx, h.pool, s.WorkspaceID, s.BotID, s.TurnID, "img.png", pngBytes)
				if err != nil {
					return err
				}
				if i == 0 {
					botImgID = staged.AttachmentID
				}
			}
			_, fifthErr = chatattachments.StageBotTurnAttachment(ctx, h.pool, s.WorkspaceID, s.BotID, s.TurnID, "fifth.png", pngBytes)
			return nil
		},
	}
	if err := wImageOnly.Process(context.Background(), queue.jobs[0]); err != nil {
		t.Fatalf("image-only worker=%v", err)
	}
	if !errors.Is(fifthErr, chatattachments.ErrTurnAttachmentLimit) {
		t.Fatalf("5th attachment err=%v, want ErrTurnAttachmentLimit", fifthErr)
	}
	var dmHist apigen.ChatHistory
	h.request(http.MethodGet, base+"/conversations/"+dm.Id.String()+"/messages", nil, owner.AccessToken, nil, false).decode(t, &dmHist)
	lastMsg := dmHist.Messages[len(dmHist.Messages)-1]
	if lastMsg.SenderType != apigen.ChatMessageSenderTypeBot || lastMsg.Content != "" || lastMsg.Attachments == nil || len(*lastMsg.Attachments) != 4 {
		t.Fatalf("image-only bot reply mismatch: %+v", lastMsg)
	}
	if getBotImg := h.request(http.MethodGet, base+"/conversations/"+dm.Id.String()+"/attachments/"+botImgID.String(), nil, owner.AccessToken, nil, false); getBotImg.status != http.StatusOK {
		t.Fatalf("GET bot attachment=%d", getBotImg.status)
	}

	// 3. Group handoff passes Bot A's attached image into Bot B's Session.TurnAttachments.
	queue.jobs = nil
	postGroup(t, h, base, owner.AccessToken, group.Id, "Atlas create a mockup and pass to Nova")
	var novaSaw []byte
	wGroup := &engine.Worker{
		Pool:    h.pool,
		Now:     h.clock.Now,
		Enqueue: queue.Enqueue,
		Execute: func(ctx context.Context, s engine.Session, emit func(engine.Event) error) error {
			if s.BotID == atlas.Id {
				if _, err := chatattachments.StageBotTurnAttachment(ctx, h.pool, s.WorkspaceID, s.BotID, s.TurnID, "mockup.png", pngBytes); err != nil {
					return err
				}
				return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "Mockup ready.\nRequest input: [\"Nova\"]"})
			}
			if len(s.TurnAttachments) > 0 {
				novaSaw = s.TurnAttachments[0].Data
			}
			return emit(engine.Event{Kind: engine.EventKindTextDelta, Text: "Reviewed mockup"})
		},
	}
	drainTurns(t, wGroup, queue, 4)
	if !bytes.Equal(novaSaw, pngBytes) {
		t.Fatalf("handoff bot Nova did not receive Atlas image bytes (len=%d)", len(novaSaw))
	}
}

func TestChatAttachmentsDraftReaper(t *testing.T) {
	t.Parallel()
	queue := &fakeTurnQueue{}
	h := newTestHarness(t, nil, harnessOpts{turnQueue: queue, chatLimit: 100})
	owner, _ := h.completeSetup("owner@example.com", "CorrectHorse123!", "Alex", "Acme", "acme")
	ws := owner.ActiveWorkspace.Id
	base := "/api/workspaces/" + ws.String()

	atlas := createPiBot(t, h, base, owner.AccessToken, "Atlas", "atlas-reap")
	var dm apigen.ChatConversation
	h.request(http.MethodPost, base+"/bots/"+atlas.Id.String()+"/dm", nil, owner.AccessToken, nil, true).decode(t, &dm)

	pngBytes := makeAttachmentPNG(t, 4, 4, color.RGBA{R: 100, G: 100, B: 100, A: 255})
	attachURL := base + "/conversations/" + dm.Id.String() + "/attachments"

	var expiredDraft, freshDraft, attachedOld apigen.ChatAttachment
	uploadMultipartAttachment(t, h, attachURL, owner.AccessToken, "file", "expired.png", pngBytes).decode(t, &expiredDraft)
	uploadMultipartAttachment(t, h, attachURL, owner.AccessToken, "file", "fresh.png", pngBytes).decode(t, &freshDraft)
	uploadMultipartAttachment(t, h, attachURL, owner.AccessToken, "file", "attached.png", pngBytes).decode(t, &attachedOld)

	if r := h.request(http.MethodPost, base+"/conversations/"+dm.Id.String()+"/messages", map[string]any{
		"id": uuid.New(), "content": "keep this", "attachmentIds": []uuid.UUID{attachedOld.Id},
	}, owner.AccessToken, nil, true); r.status != http.StatusAccepted {
		t.Fatalf("attach old draft=%d %s", r.status, r.body)
	}

	// Backdate expiredDraft to 25h before harness clock and attachedOld to 48h before harness clock.
	now := h.clock.Now().UTC()
	if _, err := h.pool.Exec(context.Background(), `UPDATE chat_attachments SET created_at = $1 WHERE id = $2`, now.Add(-25*time.Hour), expiredDraft.Id); err != nil {
		t.Fatal(err)
	}
	if _, err := h.pool.Exec(context.Background(), `UPDATE chat_attachments SET created_at = $1 WHERE id = $2`, now.Add(-48*time.Hour), attachedOld.Id); err != nil {
		t.Fatal(err)
	}

	deleted, err := h.runtime.ReapExpiredDraftAttachments(context.Background())
	if err != nil {
		t.Fatalf("ReapExpiredDraftAttachments: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("reaped=%d, want 1", deleted)
	}
	if r := h.request(http.MethodGet, attachURL+"/"+expiredDraft.Id.String(), nil, owner.AccessToken, nil, false); r.status != http.StatusNotFound {
		t.Fatalf("expired draft still exists: %d", r.status)
	}
	if r := h.request(http.MethodGet, attachURL+"/"+freshDraft.Id.String(), nil, owner.AccessToken, nil, false); r.status != http.StatusOK {
		t.Fatalf("fresh draft reaped: %d", r.status)
	}
	if r := h.request(http.MethodGet, attachURL+"/"+attachedOld.Id.String(), nil, owner.AccessToken, nil, false); r.status != http.StatusOK {
		t.Fatalf("attached old image reaped: %d", r.status)
	}
}
