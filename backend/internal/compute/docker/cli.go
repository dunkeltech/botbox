// SPDX-License-Identifier: AGPL-3.0-only

package docker

import (
	"context"
	"errors"
	"io"

	"github.com/dunkeltech/botbox/backend/internal/bots"
	"github.com/dunkeltech/botbox/backend/internal/compute"
	"github.com/dunkeltech/botbox/backend/internal/engine"
	agentv1 "github.com/dunkeltech/botbox/backend/internal/gen/proto/agent/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ErrSummaryUnsupported means the sandbox agent predates summary runs. The
// sandbox image must be rebuilt before the bot can summarize in its computer.
var ErrSummaryUnsupported = errors.New("sandbox agent does not support summary runs")

// ErrEffortUnsupported means the sandbox agent predates an effort for normal
// turns (ADR-0072). The sandbox image must be rebuilt first.
var ErrEffortUnsupported = errors.New("sandbox agent does not support an effort for turns")

// staleEffortRefusal is how an agent older than ADR-0072 refuses an effort
// outside summary mode. Current agents never send it.
const staleEffortRefusal = "system prompt and effort require summary mode"

// RunCLI streams a sandbox CLI turn through the authenticated agent connection.
func (d *Driver) RunCLI(ctx context.Context, id compute.EnvID, cli, prompt, session, model string, emit func(engine.Event) error) error {
	return d.runCLIRequest(ctx, id, &agentv1.RunCLIRequest{Cli: cli, Prompt: prompt, SessionId: session, Model: model}, emit)
}

// RunCLIWithSubscription selects a placeholder-only subscription environment.
// The real token is resolved by the external proxy, never passed over this RPC.
func (d *Driver) RunCLIWithSubscription(ctx context.Context, id compute.EnvID, cli, prompt, session, model string, subscription bool, emit func(engine.Event) error) error {
	return d.runCLIRequest(ctx, id, &agentv1.RunCLIRequest{Cli: cli, Prompt: prompt, SessionId: session, Model: model, ClaudeSubscription: subscription}, emit)
}

// RunCLIGoogleCloud runs agy inside the sandbox using AGY_ADC_AUTH and a
// placeholder metadata endpoint; the real Service Account token stays in the proxy.
func (d *Driver) RunCLIGoogleCloud(ctx context.Context, id compute.EnvID, cli, prompt, session, model, project string, emit func(engine.Event) error) error {
	return d.runCLIRequest(ctx, id, &agentv1.RunCLIRequest{
		Cli:                cli,
		Prompt:             prompt,
		SessionId:          session,
		Model:              model,
		GoogleCloudProject: project,
		AgyGoogleCloud:     true,
	}, emit)
}

// RunCLIOpenAICompatible runs Pi against the bot's workspace LLM endpoint.
// Only the model description travels over this RPC; the egress worker
// resolves the endpoint URL and key for every request (ADR-0059).
func (d *Driver) RunCLIOpenAICompatible(ctx context.Context, id compute.EnvID, prompt, session, model string, contextWindow uint32, imageInput bool, emit func(engine.Event) error) error {
	return d.runCLIRequest(ctx, id, &agentv1.RunCLIRequest{
		Cli:           "pi",
		Prompt:        prompt,
		SessionId:     session,
		Model:         model,
		PiProvider:    bots.OpenAICompatibleProvider,
		ContextWindow: contextWindow,
		ImageInput:    imageInput,
	}, emit)
}

func (d *Driver) runCLIRequest(ctx context.Context, id compute.EnvID, req *agentv1.RunCLIRequest, emit func(engine.Event) error) error {
	opts := compute.CLIRunOptionsFrom(ctx)
	if opts.Summary {
		req.Summary, req.SystemPrompt = true, opts.SystemPrompt
	}
	req.Effort = opts.Effort
	req.PinHelperModels = opts.PinHelperModels
	if len(opts.Images) > 0 {
		req.Images = make([]*agentv1.CLIImage, 0, len(opts.Images))
		for _, img := range opts.Images {
			req.Images = append(req.Images, &agentv1.CLIImage{
				Path:     img.Path,
				MimeType: img.MIME,
			})
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	client, rpcCtx, closeConn, err := d.agentClient(ctx, id)
	if err != nil {
		return err
	}
	defer closeConn()
	stream, err := client.RunCLI(rpcCtx, req)
	if err != nil {
		return err
	}
	stdout, outWriter := io.Pipe()
	stderr, errWriter := io.Pipe()
	finished := make(chan error, 1)
	go func() {
		var finalErr error
		defer func() {
			_ = outWriter.CloseWithError(finalErr)
			_ = errWriter.CloseWithError(finalErr)
			finished <- finalErr
		}()
		var stdoutBytes, stderrBytes int
		acknowledged := !req.Summary
		for {
			frame, recvErr := stream.Recv()
			if recvErr == nil && !acknowledged {
				// An agent without summary mode would run the request as a
				// normal turn with tools. Stop it before reading its output.
				if !frame.SummaryMode {
					finalErr = engine.WithFailureCode(engine.FailureCLIUnavailable, ErrSummaryUnsupported)
					return
				}
				acknowledged = true
				continue
			}
			if recvErr != nil {
				switch {
				case status.Code(recvErr) == codes.InvalidArgument && status.Convert(recvErr).Message() == staleEffortRefusal:
					finalErr = engine.WithFailureCode(engine.FailureSandboxOutdated, ErrEffortUnsupported)
				case status.Code(recvErr) == codes.ResourceExhausted:
					// The agent stopped the CLI at its output limit.
					finalErr = engine.WithFailureCode(engine.FailureOutputLimit, recvErr)
				case !errors.Is(recvErr, io.EOF):
					finalErr = recvErr
				}
				return
			}
			if frame.Exited {
				if frame.ExitCode != 0 {
					finalErr = errors.New("CLI returned nonzero exit code")
				}
				return
			}
			writer, received, limit := outWriter, &stdoutBytes, bots.MaxCLIStdoutBytes
			if frame.Stderr {
				writer, received, limit = errWriter, &stderrBytes, bots.MaxCLIStderrBytes
			}
			// The agent runs as the bot user, so a bot can replace it. Its
			// limit is checked again here to keep the worker bounded (ADR-0004).
			if *received += len(frame.Data); *received > limit {
				finalErr = engine.WithFailureCode(engine.FailureOutputLimit, engine.ErrOutputLimit)
				return
			}
			if _, e := writer.Write(frame.Data); e != nil {
				finalErr = e
				return
			}
		}
	}()
	parseErr := engine.Stream(ctx, req.Cli, stdout, stderr, emit)
	cancel()
	recvErr := <-finished
	if parseErr != nil {
		return parseErr
	}
	return recvErr
}
