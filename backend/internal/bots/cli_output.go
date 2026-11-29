// SPDX-License-Identifier: AGPL-3.0-only

package bots

// Raw CLI output limits for one turn. The agent stops the CLI when a stream
// passes its limit, and the API worker enforces the same limits again because
// the agent runs as the bot user and cannot be trusted (ADR-0004).
const (
	// MaxCLIStdoutBytes is larger than the API's parsed-record budget because
	// Claude Code writes each image Read as one record of about 1.3 MB, and the
	// API drops that payload without keeping it. 64 MiB allows about 48 such
	// reads in one turn.
	MaxCLIStdoutBytes = 64 << 20
	// MaxCLIStderrBytes keeps the earlier limit. The API only drains stderr.
	MaxCLIStderrBytes = 8 << 20
)
