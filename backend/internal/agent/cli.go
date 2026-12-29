// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/bots"
	agentv1 "github.com/dunkeltech/botbox/backend/internal/gen/proto/agent/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func jsonMarshalLine(v any) ([]byte, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// agySettings applies to one agy run and is never saved, so a person's own
// interactive agy settings in the same home stay unchanged.
const agySettings = `{"modelProvider":"gemini"}`

// RunCLI streams a fixed CLI binary inside the isolated bot sandbox.
// The request context owns the process group, including tool subprocesses.
func (s *Server) RunCLI(req *agentv1.RunCLIRequest, stream grpc.ServerStreamingServer[agentv1.RunCLIResponse]) error {
	if req == nil || strings.TrimSpace(req.Prompt) == "" || len(req.Prompt) > 65536 || len(req.SessionId) > 255 || len(req.Model) > 100 {
		return status.Error(codes.InvalidArgument, "invalid CLI turn")
	}
	if req.ClaudeSubscription && req.Cli != "claude" {
		return status.Error(codes.InvalidArgument, "subscription authentication requires Claude CLI")
	}
	if req.AgyGoogleCloud && (req.Cli != "agy" || !bots.ValidGoogleCloudProject(req.GoogleCloudProject)) {
		return status.Error(codes.InvalidArgument, "Google Cloud mode requires agy and a valid project ID")
	}
	if !req.AgyGoogleCloud && req.GoogleCloudProject != "" {
		return status.Error(codes.InvalidArgument, "Google Cloud project requires Google Cloud mode")
	}
	if err := validSummaryRequest(req); err != nil {
		return err
	}
	piEndpoint, err := piEndpointFromRequest(req)
	if err != nil {
		return err
	}
	if piEndpoint != nil && req.Effort != "" {
		// Endpoint models do not advertise reasoning support (ADR-0059).
		return status.Error(codes.InvalidArgument, "effort is not available for LLM endpoints")
	}
	resolvedImages, cleanupImages, err := prepareCLIImages(s.homeDir, req.Cli, req.Images, req.Summary)
	if err != nil {
		return err
	}
	defer cleanupImages()
	timeout := bots.DefaultTurnTimeout
	// gRPC carries the worker's per-turn deadline. Keep an agent-side cap
	// for callers without one or with a deadline beyond the supported limit.
	if deadline, ok := stream.Context().Deadline(); ok {
		timeout = min(time.Until(deadline), bots.MaxTurnTimeout)
	}
	ctx, cancel := context.WithTimeout(stream.Context(), timeout)
	defer cancel()

	var args []string
	prompt := req.Prompt
	if req.Summary && req.SystemPrompt != "" && (req.Cli == "codex" || req.Cli == "agy") {
		// Codex and agy have no option that replaces their system prompt.
		prompt = req.SystemPrompt + "\n\n" + req.Prompt
	}
	input := []byte(prompt)
	switch req.Cli {
	case "claude":
		args = []string{"-p", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json", "--include-partial-messages"}
		if req.Summary {
			// No built-in tools, no MCP servers and no saved session: the
			// summary model only rewrites text (ADR-0062).
			args = append(args, "--tools", "", "--strict-mcp-config", "--no-session-persistence")
			if req.SystemPrompt != "" {
				args = append(args, "--system-prompt", req.SystemPrompt)
			}
		} else {
			// Built-in WebFetch/WebSearch phone home to claude.ai and fail in the sandbox
			// before ever reaching the per-bot egress proxy; use curl or desktop browser tools.
			args = append(args, "--dangerously-skip-permissions", "--disallowedTools", "WebFetch,WebSearch")
		}
		if req.Effort != "" {
			args = append(args, "--effort", req.Effort)
		}
		if req.SessionId != "" {
			args = append(args, "--resume", req.SessionId)
		}
		var marshalErr error
		input, marshalErr = claudeUserStreamInput(prompt, resolvedImages)
		if marshalErr != nil {
			return status.Error(codes.Internal, "failed to encode CLI prompt")
		}
	case "codex":
		args = []string{"exec", "--json"}
		if req.Summary {
			// Codex cannot turn its tools off. Without the bypass, a read-only
			// sandbox, no MCP servers and an ephemeral session keep the
			// summary run as close to text-only as Codex allows (ADR-0062).
			args = append(args, "--ephemeral", "--skip-git-repo-check", "-s", "read-only", "-c", "mcp_servers={}")
		} else {
			args = append(args, "--dangerously-bypass-approvals-and-sandbox", "--skip-git-repo-check")
		}
		if req.Effort != "" {
			args = append(args, "-c", "model_reasoning_effort=\""+req.Effort+"\"")
		}
		for _, img := range resolvedImages {
			// Single-token flag form guarantees stdin "-" is never consumed as an image path.
			args = append(args, "--image="+img.llmPath)
		}
		if req.SessionId != "" {
			args = append(args, "resume", req.SessionId)
		}
		args = append(args, "-")
	case "pi":
		validModel := bots.ValidOpenRouterModel(req.Model)
		if piEndpoint != nil {
			validModel = bots.ValidEndpointModel(req.Model)
		}
		if !validModel || (req.SessionId != "" && !piSessionID.MatchString(req.SessionId)) {
			return status.Error(codes.InvalidArgument, "invalid Pi model or session")
		}
		args = []string{"--mode", "json", "--offline", "--no-approve"}
		if req.Summary {
			// No tools, no MCP and no saved session (ADR-0062).
			args = append(args, "--no-tools", "--no-mcp", "--no-extensions", "--no-skills", "--no-prompt-templates", "--no-session",
				"--provider", piProviderID(piEndpoint), "--api-key", "botbox-placeholder")
			if req.SystemPrompt != "" {
				args = append(args, "--system-prompt", req.SystemPrompt)
			}
		} else {
			args = append(args, "--no-extensions", "--extension", "builtin:mcp",
				"--no-skills", "--no-prompt-templates", "--provider", piProviderID(piEndpoint), "--api-key", "botbox-placeholder",
				"--session-dir", filepath.Join(s.homeDir, ".botbox", "pi-sessions"))
		}
		if req.Effort != "" {
			args = append(args, "--thinking", req.Effort)
		}
		if req.SessionId != "" {
			args = append(args, "--session-id", req.SessionId)
		}
		if piEndpoint == nil || piEndpoint.imageInput {
			for _, img := range resolvedImages {
				args = append(args, "@"+img.llmPath)
			}
		}
	case "agy":
		seconds := max(1, (timeout+time.Second-1)/time.Second)
		args = []string{"--input-format", "stream-json", "--output-format", "stream-json", "--print-timeout", fmt.Sprintf("%ds", seconds)}
		if req.Summary {
			// agy has no switch for its tools. Without
			// --dangerously-skip-permissions a headless run cannot approve
			// any tool call, so the summary stays text-only (ADR-0062).
			// Chat content must not expand into slash commands either.
			args = append(args, "--disable-slash-commands")
		} else {
			// Headless agy cannot ask for permission and would deny every tool, so
			// the sandbox is the boundary here, as for claude and codex.
			args = append(args, "--dangerously-skip-permissions")
		}
		if req.Effort != "" {
			args = append(args, "--effort", req.Effort)
		}
		if !req.AgyGoogleCloud {
			// modelProvider "gemini" selects the Gemini API with GEMINI_API_KEY
			// instead of a Google sign-in. The proxy holds the real key (ADR-0040).
			args = append(args, "--settings", agySettings)
		}
		if req.SessionId != "" {
			args = append(args, "--conversation", req.SessionId)
		}
		input, _ = json.Marshal(map[string]any{"event": "user", "message": map[string]string{"role": "user", "content": prompt}})
		input = append(input, '\n')
	default:
		return status.Error(codes.InvalidArgument, "unsupported CLI")
	}
	proxy := strings.TrimSpace(os.Getenv("HTTP_PROXY"))
	var proxyHost string
	if proxy != "" {
		if parsedProxy, parseErr := url.Parse(proxy); parseErr == nil {
			proxyHost = strings.TrimSpace(parsedProxy.Host)
		}
	}
	if req.AgyGoogleCloud && proxyHost == "" {
		return status.Error(codes.FailedPrecondition, "Google Cloud mode requires the LLM proxy")
	}
	var assignedSlugs []string
	// A summary run uses no MCP servers, so it neither looks them up nor
	// installs their configuration.
	if proxy != "" && !req.Summary {
		assignedSlugs = DiscoverAssignedMCPSlugs(ctx, proxy)
	}
	piConfig := ""
	if req.Cli == "pi" {
		if proxy == "" {
			return status.Error(codes.FailedPrecondition, "Pi requires the LLM proxy")
		}
		// A fresh config keeps managed runs independent of interactive Pi logins and extensions.
		var err error
		piConfig, err = os.MkdirTemp("", "botbox-pi-")
		if err != nil {
			return status.Error(codes.Internal, "cannot prepare Pi configuration")
		}
		defer func() { _ = os.RemoveAll(piConfig) }()
		if err := writePiConfig(piConfig, proxy, assignedSlugs, piEndpoint); err != nil {
			return status.Error(codes.Internal, "cannot prepare Pi configuration")
		}
	} else if !req.Summary {
		// Summary runs keep the installed MCP configuration untouched.
		if configPath, mcpErr := InstallBotMCPServers(req.Cli, s.homeDir, assignedSlugs); mcpErr == nil && req.Cli == "claude" && configPath != "" {
			args = append(args, "--mcp-config", configPath)
		}
	}
	if req.Model != "" {
		model := req.Model
		if req.Cli == "pi" {
			// Pi consumes the first provider prefix. Preserve IDs that contain
			// slashes, such as openrouter/auto or thinkingmachines/inkling-2-mini.
			model = piProviderID(piEndpoint) + "/" + model
		}
		args = append(args, "--model", model)
	}
	binary := req.Cli
	if configured := s.cliBinaries[req.Cli]; configured != "" {
		binary = configured
	}
	//nolint:gosec // only fixed CLI names or trusted server options select a binary
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = s.homeDir
	cmd.Stdin = strings.NewReader(string(input))
	cmd.Env = sanitizedSandboxEnv(s.homeDir)
	for _, key := range []string{"HTTP_PROXY", "HTTPS_PROXY", "SSL_CERT_FILE", "NODE_EXTRA_CA_CERTS", "REQUESTS_CA_BUNDLE", "GIT_SSL_CAINFO"} {
		if value := os.Getenv(key); value != "" {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	if proxy != "" {
		// Bypass the egress HTTP forward proxy for direct control-plane proxy endpoints like http://egress:8081/mcp/*.
		noProxy := appendNoProxyHost(os.Getenv("NO_PROXY"), proxy)
		trimmedProxy := strings.TrimRight(proxy, "/")
		cmd.Env = append(cmd.Env,
			"NO_PROXY="+noProxy,
			"no_proxy="+noProxy,
			"http_proxy="+proxy,
			"https_proxy="+proxy,
		)
		if req.Cli != "pi" {
			cmd.Env = append(cmd.Env, "ANTHROPIC_BASE_URL="+trimmedProxy+"/llm/anthropic", "OPENAI_BASE_URL="+trimmedProxy+"/llm/openai/v1")
		}
		if req.Cli == "agy" && !req.AgyGoogleCloud {
			cmd.Env = append(cmd.Env, "GOOGLE_GEMINI_BASE_URL="+trimmedProxy+"/llm/google")
		}
	} else if noProxy := strings.TrimSpace(os.Getenv("NO_PROXY")); noProxy != "" {
		cmd.Env = append(cmd.Env, "NO_PROXY="+noProxy, "no_proxy="+noProxy)
	}
	if req.Cli == "pi" {
		cmd.Env = append(cmd.Env, "PI_CODING_AGENT_DIR="+piConfig, "PI_TELEMETRY=0")
	} else if req.ClaudeSubscription {
		cmd.Env = append(cmd.Env, "CLAUDE_CODE_OAUTH_TOKEN=botbox-placeholder")
	} else {
		cmd.Env = append(cmd.Env, "ANTHROPIC_API_KEY=botbox-placeholder")
	}
	cmd.Env = append(cmd.Env, claudeHelperModelEnv(req)...)
	if req.Cli != "pi" {
		cmd.Env = append(cmd.Env, "OPENAI_API_KEY=botbox-placeholder")
	}
	if req.Cli == "agy" {
		if req.AgyGoogleCloud {
			cmd.Env = append(cmd.Env,
				"AGY_ADC_AUTH=true",
				"GOOGLE_CLOUD_PROJECT="+req.GoogleCloudProject,
				"GCE_METADATA_HOST="+proxyHost,
			)
		} else {
			cmd.Env = append(cmd.Env, "GEMINI_API_KEY=botbox-placeholder")
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return status.Error(codes.Internal, "cannot open CLI output")
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return status.Error(codes.Internal, "cannot open CLI stderr")
	}
	if req.Summary {
		// The acknowledgement comes before the CLI starts, so a caller never
		// waits on a summary that an older agent runs as a normal turn.
		if err = stream.Send(&agentv1.RunCLIResponse{SummaryMode: true}); err != nil {
			return status.Error(codes.Canceled, "CLI turn interrupted")
		}
	}
	if err = cmd.Start(); err != nil {
		return status.Error(codes.FailedPrecondition, "CLI binary unavailable")
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var overLimit atomic.Bool
	copyPipe := func(reader io.Reader, isStderr bool, limit int) {
		defer wg.Done()
		buffer := make([]byte, 32768)
		total := 0
		for {
			n, readErr := reader.Read(buffer)
			if n > 0 {
				total += n
				// Check before sending, so the API never receives more than
				// limit bytes from an honest agent and can treat more as hostile.
				if total > limit {
					overLimit.Store(true)
					cancel()
					return
				}
				mu.Lock()
				sendErr := stream.Send(&agentv1.RunCLIResponse{Data: append([]byte(nil), buffer[:n]...), Stderr: isStderr})
				mu.Unlock()
				if sendErr != nil {
					cancel()
					return
				}
			}
			if readErr != nil {
				return
			}
		}
	}
	wg.Add(2)
	go copyPipe(stdout, false, bots.MaxCLIStdoutBytes)
	go copyPipe(stderr, true, bots.MaxCLIStderrBytes)
	wg.Wait()
	runErr := cmd.Wait()
	if overLimit.Load() {
		// A distinct code lets the worker report an output limit instead of
		// a provider failure or a user stop.
		return status.Error(codes.ResourceExhausted, "CLI output limit exceeded")
	}
	if ctx.Err() != nil {
		return status.Error(codes.Canceled, "CLI turn interrupted")
	}
	code := int32(0)
	if runErr != nil {
		var exit *exec.ExitError
		if errors.As(runErr, &exit) {
			//nolint:gosec // POSIX process exit codes fit in int32
			code = int32(exit.ExitCode())
		} else {
			return status.Error(codes.Internal, "CLI execution failed")
		}
	}
	return stream.Send(&agentv1.RunCLIResponse{Exited: true, ExitCode: code})
}

func appendNoProxyHost(existing, proxyURL string) string {
	entries := []string{"localhost", "127.0.0.1", "::1"}
	if strings.TrimSpace(existing) != "" {
		entries = entries[:0]
		for _, part := range strings.Split(existing, ",") {
			if p := strings.TrimSpace(part); p != "" {
				entries = append(entries, p)
			}
		}
	}
	if u, err := url.Parse(proxyURL); err == nil {
		if host := strings.TrimSpace(u.Hostname()); host != "" && !slices.Contains(entries, host) {
			entries = append(entries, host)
		}
	}
	return strings.Join(entries, ",")
}

// maxSummarySystemPrompt bounds the system prompt of a summary run. It
// travels as a process argument for Claude Code and Pi.
const maxSummarySystemPrompt = 16 << 10

// validSummaryRequest keeps the summary fields to summary runs and checks the
// effort, which reaches a command line, against the levels of the run. A summary
// never resumes a session, so it cannot read or extend a turn's history.
func validSummaryRequest(req *agentv1.RunCLIRequest) error {
	if !req.Summary {
		if req.SystemPrompt != "" {
			return status.Error(codes.InvalidArgument, "system prompt requires summary mode")
		}
		if req.Effort != "" && !bots.ValidTurnEffort(req.Effort) {
			return status.Error(codes.InvalidArgument, "invalid effort")
		}
		return nil
	}
	if req.SessionId != "" || len(req.SystemPrompt) > maxSummarySystemPrompt || strings.ContainsRune(req.SystemPrompt, 0) {
		return status.Error(codes.InvalidArgument, "invalid summary run")
	}
	switch req.Effort {
	case "", bots.SummaryEffortLow, bots.SummaryEffortMedium, bots.SummaryEffortHigh:
		return nil
	default:
		return status.Error(codes.InvalidArgument, "invalid summary effort")
	}
}

// claudeHelperModelEnv points Claude Code's background, subagent and alias
// models at the bot's model. Behind an AI gateway the defaults have other IDs
// and usually no price, so the proxy would refuse them (ADR-0064).
func claudeHelperModelEnv(req *agentv1.RunCLIRequest) []string {
	if !req.PinHelperModels || req.Cli != "claude" || req.Model == "" {
		return nil
	}
	return []string{
		"ANTHROPIC_DEFAULT_OPUS_MODEL=" + req.Model,
		"ANTHROPIC_DEFAULT_SONNET_MODEL=" + req.Model,
		"ANTHROPIC_DEFAULT_HAIKU_MODEL=" + req.Model,
		"ANTHROPIC_SMALL_FAST_MODEL=" + req.Model,
		"CLAUDE_CODE_SUBAGENT_MODEL=" + req.Model,
	}
}
