// SPDX-License-Identifier: AGPL-3.0-only

package compute

import "context"

// CLIImage identifies a staged image file in /home/bot/.botbox/attachments
// (and optional bytes for native ACP) passed into a CLI turn.
type CLIImage struct {
	Path string
	MIME string
	Data []byte
}

// CLIRunOptions selects a summary run of a sandbox CLI (ADR-0062) and other
// per-run settings that the turn preflight decides. It travels
// in the context because every CLI variant of a driver ends in one request
// builder; widening each RunCLI signature would add the same three fields
// to five interfaces.
type CLIRunOptions struct {
	// Summary runs a one-shot call without a saved session and, where the CLI
	// allows it, without tools.
	Summary bool
	// SystemPrompt replaces the CLI's system prompt in a summary run.
	SystemPrompt string
	// Effort is the reasoning effort of the run or empty for the CLI's
	// default. Bot turns also accept xhigh and max (ADR-0072).
	Effort string
	// PinHelperModels makes Claude Code use the bot's model for its
	// background and subagent requests too. Behind an AI gateway, its default
	// helper models have other IDs and usually no price (ADR-0064).
	PinHelperModels bool
	// Images attaches staged chat images to the CLI turn.
	Images []CLIImage
}

type cliRunOptionsKey struct{}

// WithCLIRunOptions returns a context that selects opts for the next CLI run.
func WithCLIRunOptions(ctx context.Context, opts CLIRunOptions) context.Context {
	return context.WithValue(ctx, cliRunOptionsKey{}, opts)
}

// CLIRunOptionsFrom returns the options of ctx, or a normal run.
func CLIRunOptionsFrom(ctx context.Context) CLIRunOptions {
	opts, _ := ctx.Value(cliRunOptionsKey{}).(CLIRunOptions)
	return opts
}
