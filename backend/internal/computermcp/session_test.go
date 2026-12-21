// SPDX-License-Identifier: AGPL-3.0-only

package computermcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/dunkeltech/botbox/backend/internal/chatattachments"
	"github.com/dunkeltech/botbox/backend/internal/compute"
	"github.com/dunkeltech/botbox/backend/internal/desk"
	"github.com/dunkeltech/botbox/backend/internal/knowledge"
	"github.com/google/uuid"
)

type fixtureComputer struct {
	calls []compute.EnvID
	files map[string][]byte
}

func (f *fixtureComputer) DesktopAction(_ context.Context, id compute.EnvID, name string, _ []byte) (desk.Result, error) {
	f.calls = append(f.calls, id)
	if name == "screenshot" {
		return desk.Result{Text: "desktop", Image: []byte("fixture image"), Mime: "image/png"}, nil
	}
	return desk.Result{Text: "clicked"}, nil
}

func (f *fixtureComputer) ListFiles(_ context.Context, id compute.EnvID, _ string) ([]compute.FileEntry, error) {
	f.calls = append(f.calls, id)
	return []compute.FileEntry{{Name: "example.txt", Path: "/home/bot/example.txt"}}, nil
}

func (f *fixtureComputer) WriteFile(_ context.Context, id compute.EnvID, path string, content []byte) error {
	f.calls = append(f.calls, id)
	f.files[path] = content
	return nil
}

func (f *fixtureComputer) ReadFile(_ context.Context, id compute.EnvID, path string) ([]byte, error) {
	f.calls = append(f.calls, id)
	return f.files[path], nil
}

func (f *fixtureComputer) OpenTerminal(_ context.Context, id compute.EnvID, cmd Command) (Terminal, error) {
	f.calls = append(f.calls, id)
	if cmd.Program != "go" || cmd.Workdir != "/home/bot" {
		return nil, errors.New("wrong terminal target")
	}
	return &fixtureTerminal{frames: []TerminalFrame{{Data: []byte("ok")}, {Exited: true}}}, nil
}

type fixtureTerminal struct {
	frames []TerminalFrame
}

func (f *fixtureTerminal) Receive() (TerminalFrame, error) {
	if len(f.frames) == 0 {
		return TerminalFrame{}, io.EOF
	}
	frame := f.frames[0]
	f.frames = f.frames[1:]
	return frame, nil
}

func (*fixtureTerminal) SendInput([]byte, bool) error { return nil }
func (*fixtureTerminal) Close()                       {}

func TestComputerSessionRoutesEachToolToExistingWorkSandbox(t *testing.T) {
	computer := &fixtureComputer{files: make(map[string][]byte)}
	allowed := true
	s := NewSession(computer, "work-sandbox", func(context.Context) error {
		if !allowed {
			return errors.New("human has control")
		}
		return nil
	})
	defer s.Close()
	for _, tc := range []struct{ name, args, want string }{
		{"write_file", `{"path":"example.txt","content":"fixture"}`, "File written"},
		{"read_file", `{"path":"example.txt"}`, "fixture"},
		{"exec", `{"command":"go","args":["test"],"workdir":"/home/bot"}`, "stdout"},
		{"screenshot", "{}", "image/png"},
		{"click", `{"x":14,"y":30}`, "clicked"},
	} {
		result, err := s.Call(t.Context(), tc.name, json.RawMessage(tc.args))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		data, err := json.Marshal(result)
		if err != nil || !strings.Contains(string(data), tc.want) {
			t.Fatalf("%s result = %s, %v", tc.name, data, err)
		}
	}
	for _, id := range computer.calls {
		if id != "work-sandbox" {
			t.Fatalf("operation escaped to %s", id)
		}
	}
	before := len(computer.calls)
	for _, tc := range []struct{ name, args string }{
		{"write_file", `{"path":"missing-content"}`},
		{"click", `{"x":-1,"y":0}`},
		{"read_file", `{"path":"x","bot_id":"another-bot"}`},
		{"request_secret", "{}"},
		{"terminal_read", `{"terminal_id":"unknown"}`},
		{"exec", `{"command":"go","timeout_ms":300001}`},
	} {
		if _, err := s.Call(t.Context(), tc.name, json.RawMessage(tc.args)); err == nil {
			t.Fatalf("invalid %s was accepted", tc.name)
		}
	}
	allowed = false
	if _, err := s.Call(t.Context(), "screenshot", json.RawMessage("{}")); err == nil {
		t.Fatal("took screenshot under human control")
	}
	if len(computer.calls) != before {
		t.Fatal("a denied request reached the sandbox")
	}
}

type imageReaderFixture struct {
	fixtureComputer
	readImageCalled bool
}

func (f *imageReaderFixture) ReadImageFile(_ context.Context, id compute.EnvID, path string) ([]byte, string, error) {
	f.calls = append(f.calls, id)
	f.readImageCalled = true
	data, ok := f.files[path]
	if !ok {
		return nil, "", errors.New("not found")
	}
	return data, "image/png", nil
}

func TestComputerSessionReadAndAttachChatImage(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 6, 6))
	img.Set(1, 1, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	pngBytes := pngBuf.Bytes()

	computer := &imageReaderFixture{fixtureComputer: fixtureComputer{files: map[string][]byte{
		"chart.png": pngBytes,
		"bad.txt":   []byte("not an image"),
	}}}
	s := NewSession(computer, "work-sandbox", func(context.Context) error { return nil })
	defer s.Close()

	// read_image succeeds via ImageFileReader and returns base64 image block.
	res, err := s.Call(t.Context(), "read_image", json.RawMessage(`{"path":"chart.png"}`))
	if err != nil {
		t.Fatalf("read_image: %v", err)
	}
	if !computer.readImageCalled {
		t.Fatal("expected ImageFileReader.ReadImageFile to be called")
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), base64.StdEncoding.EncodeToString(pngBytes)) {
		t.Fatalf("read_image missing base64 payload: %s", encoded)
	}

	// read_image rejects non-image payload.
	if _, err := s.Call(t.Context(), "read_image", json.RawMessage(`{"path":"bad.txt"}`)); err == nil {
		t.Fatal("expected read_image to reject non-image")
	}

	// attach_chat_image fails when callback is nil.
	if _, err := s.Call(t.Context(), "attach_chat_image", json.RawMessage(`{"path":"chart.png"}`)); err == nil {
		t.Fatal("expected attach_chat_image without callback to fail")
	}

	var gotName string
	var gotData []byte
	attID := uuid.New()
	s.SetAttachChatImage(func(_ context.Context, filename string, data []byte) (chatattachments.StagedAttachment, error) {
		gotName = filename
		gotData = data
		return chatattachments.StagedAttachment{
			AttachmentID: attID,
			Filename:     filename,
			MimeType:     "image/png",
			Width:        6,
			Height:       6,
			SizeBytes:    int32(len(data)), // #nosec G115 -- small test PNG fixture
		}, nil
	})
	attachRes, err := s.Call(t.Context(), "attach_chat_image", json.RawMessage(`{"path":"chart.png","filename":"output.png"}`))
	if err != nil {
		t.Fatalf("attach_chat_image: %v", err)
	}
	attachJSON, _ := json.Marshal(attachRes)
	if gotName != "output.png" || !bytes.Equal(gotData, pngBytes) || !strings.Contains(string(attachJSON), attID.String()) {
		t.Fatalf("attach_chat_image mismatch: name=%q json=%s", gotName, attachJSON)
	}

	// Callback error propagates.
	s.SetAttachChatImage(func(context.Context, string, []byte) (chatattachments.StagedAttachment, error) {
		return chatattachments.StagedAttachment{}, errors.New("turn limit exceeded")
	})
	if _, err := s.Call(t.Context(), "attach_chat_image", json.RawMessage(`{"path":"chart.png"}`)); err == nil {
		t.Fatal("expected callback error to propagate")
	}
}

func TestComputerSessionRunsKnowledgeToolsForItsTurn(t *testing.T) {
	allowed, calls := true, 0
	s := NewSession(&fixtureComputer{}, "work-sandbox", func(context.Context) error {
		if !allowed {
			return errors.New("turn has ended")
		}
		return nil
	})
	defer s.Close()
	if _, err := s.Call(t.Context(), "knowledge_search", json.RawMessage(`{}`)); err == nil {
		t.Fatal("a session without the knowledge base accepted a call")
	}
	var toolErr error
	s.SetKnowledgeTool(func(_ context.Context, name string, raw json.RawMessage) (string, error) {
		calls++
		return name + string(raw), toolErr
	})
	call := func(name, args string) (string, bool, error) {
		t.Helper()
		result, err := s.Call(t.Context(), name, json.RawMessage(args))
		raw, marshalErr := json.Marshal(result)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		return string(raw), Failed(result), err
	}
	if out, failed, err := call("knowledge_search", `{"query":"mail"}`); err != nil || failed || !strings.Contains(out, "knowledge_search") || strings.Contains(out, "isError") {
		t.Fatalf("search = %s %v %v", out, failed, err)
	}
	// The model must learn why a call was refused. Internal errors stay hidden.
	toolErr = knowledge.ErrVersionConflict
	if out, failed, err := call("knowledge_suggest", `{"reason":"x"}`); err != nil || !failed || !strings.Contains(out, "read it again") || !strings.Contains(out, `"isError":true`) {
		t.Fatalf("refused suggestion = %s %v %v", out, failed, err)
	}
	toolErr = errors.New("pq: connection string")
	if out, failed, err := call("knowledge_read", `{}`); err != nil || !failed || strings.Contains(out, "pq:") {
		t.Fatalf("internal error = %s %v %v", out, failed, err)
	}

	before := calls
	for _, tc := range [][2]string{
		{"knowledge_approve", `{}`}, {"knowledge_delete", `{}`}, {"mcp__x__knowledge_search", `{}`}, {"knowledge-search", `{}`}, {"memory_save", `{}`},
		{"knowledge_search", `{"workspace_id":"other"}`}, {"knowledge_search", `[]`}, {"knowledge_suggest", `{"title":1}`},
	} {
		if _, _, err := call(tc[0], tc[1]); err == nil {
			t.Errorf("%s %s was accepted", tc[0], tc[1])
		}
	}
	allowed = false
	if _, _, err := call("knowledge_search", `{}`); err == nil {
		t.Error("a call after the turn was accepted")
	}
	if calls != before {
		t.Fatal("a refused call reached the knowledge base")
	}
}

func TestComputerSessionRunsBuildToolsForItsTurn(t *testing.T) {
	allowed, calls := true, 0
	s := NewSession(&fixtureComputer{}, "work-sandbox", func(context.Context) error {
		if !allowed {
			return errors.New("turn has ended")
		}
		return nil
	})
	defer s.Close()
	const result = `{"turn_id":"7b0c3c1e-6a53-4a52-9d0e-0d2f4f6f0a11","summary":"Done"}`
	// A chat turn of the bot has no build tools.
	if _, err := s.Call(t.Context(), "submit_step_result", json.RawMessage(result)); err == nil {
		t.Fatal("a session outside a build run accepted a call")
	}
	var toolErr error
	s.SetBuildTool(func(_ context.Context, name string, raw json.RawMessage) (string, error) {
		calls++
		return name + string(raw), toolErr
	})
	for _, tc := range [][2]string{
		{"submit_step_result", result},
		{"submit_review", `{"turn_id":"7b0c3c1e-6a53-4a52-9d0e-0d2f4f6f0a11","summary":"Good","commit_sha":"abcdef1","verdict":"approve","findings":[{"text":"x","line":1}]}`},
		{"ask_people", `{"question":"Comma?","options":["Yes"]}`},
		{"assign_subtasks", `{"parts":[{"title":"API","instructions":"Build it."}]}`},
	} {
		out, err := s.Call(t.Context(), tc[0], json.RawMessage(tc[1]))
		if err != nil || Failed(out) {
			t.Errorf("%s = %v %v", tc[0], out, err)
		}
	}
	if calls != 4 {
		t.Fatalf("calls = %d, want 4", calls)
	}
	toolErr = errors.New("refused")
	if out, err := s.Call(t.Context(), "submit_step_result", json.RawMessage(result)); err != nil || !Failed(out) {
		t.Fatalf("refused call = %v %v", out, err)
	}

	before := calls
	for _, tc := range [][2]string{
		{"approve_run", `{}`}, {"submit-step-result", result}, {"mcp__botbox_team__submit_step_result", result},
		{"submit_step_result", `{"summary":"x","bot_id":"other"}`}, {"submit_step_result", `{"summary":"x","workspace_id":"other"}`},
		{"submit_step_result", `[]`}, {"submit_step_result", `{"summary":1}`}, {"assign_subtasks", `{"parts":"all"}`},
	} {
		if _, err := s.Call(t.Context(), tc[0], json.RawMessage(tc[1])); err == nil {
			t.Errorf("%s %s was accepted", tc[0], tc[1])
		}
	}
	allowed = false
	if _, err := s.Call(t.Context(), "submit_step_result", json.RawMessage(result)); err == nil {
		t.Error("a call after the turn was accepted")
	}
	if calls != before {
		t.Fatal("a refused call reached the build run")
	}
}

func TestToolCatalogAndProxyImageShareOneVersion(t *testing.T) {
	names := map[string]bool{}
	for name := range ModelTools() {
		names[name] = true
	}
	for _, name := range []string{"knowledge_search", "knowledge_read", "knowledge_suggest", "submit_step_result", "submit_review", "ask_people", "assign_subtasks"} {
		if !names["mcp_"+ServerName+"_"+name] {
			t.Errorf("%s is missing from the model tools", name)
		}
	}
	if knowledge.NativeServer != ServerName {
		t.Errorf("prompt names server %q, the session runs %q", knowledge.NativeServer, ServerName)
	}
	dockerfile, err := os.ReadFile("../../../images/egress-proxy/Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(dockerfile), `LABEL botbox.agy_acp_tools="`+ToolsVersion+`"`) {
		t.Errorf("the egress proxy image does not carry tools version %s", ToolsVersion)
	}
}
