// SPDX-License-Identifier: AGPL-3.0-only

package mitmproxy

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	// The command list comes before the pack and is small. A push that needs
	// more is refused by the gate rather than buffered (ADR-0047).
	maxGitCommandBytes = 1 << 20
	maxGitCommands     = 1000
	// Drain a held push so git reads the rejection instead of a broken pipe.
	maxHeldPushDrainBytes = 256 << 20
	gitPktMax             = 65520
	// A slow database holds the push with 503 instead of hanging git.
	gitPushGateTimeout = 15 * time.Second
	gitReceivePackPath = "/git-receive-pack"
	gitReceivePackType = "application/x-git-receive-pack-request"
)

var errGitCommands = errors.New("unreadable git-receive-pack command list")

// GitRefUpdate is one ref-update command of a git-receive-pack request.
// An all-zero OldOID creates the ref and an all-zero NewOID deletes it.
type GitRefUpdate struct {
	Ref    string
	OldOID string
	NewOID string
}

// GitPush is a git-receive-pack request the proxy holds until GitPushGate
// decides. Repository is the host and path without "/git-receive-pack" or a
// ".git" suffix, in lower case, so one repository has one key.
type GitPush struct {
	Host       string
	Repository string
	Updates    []GitRefUpdate
	// Unreadable means the proxy could not read the command list. The gate
	// must hold it whenever a protected-branch rule could apply.
	Unreadable bool
}

// GitPushDecision is the gate's answer. A held push never reaches the Git
// host. Refs maps a held ref to the reason git shows the bot; refs that are
// not listed get Reason. Reasons must not contain secrets.
type GitPushDecision struct {
	Allow  bool
	Reason string
	Refs   map[string]string
}

// GitPushGate decides whether a git-receive-pack request may reach the Git
// host. An error holds the push and answers 503.
type GitPushGate func(context.Context, GitPush) (GitPushDecision, error)

// summary is the reason of the first ref the gate named, so a one-ref push
// shows its own reason and not the one for refs held along with it.
func (d GitPushDecision) summary(updates []GitRefUpdate) string {
	for _, update := range updates {
		if reason, ok := d.Refs[update.Ref]; ok {
			return reason
		}
	}
	return d.Reason
}

type gitCommandList struct {
	updates      []GitRefUpdate
	reportStatus bool
	sideBand     int
}

// isGitReceivePack matches Smart HTTP pushes by path or content type, so a
// host that routes case-insensitively or without ".git" is still covered.
func isGitReceivePack(r *http.Request) bool {
	if r.Method != http.MethodPost {
		return false
	}
	clean := strings.TrimSuffix(strings.ToLower(cleanRequestPath(r.URL.Path)), "/")
	if strings.HasSuffix(clean, gitReceivePackPath) {
		return true
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && strings.EqualFold(mediaType, gitReceivePackType)
}

func gitRepositoryKey(host, rawPath string) string {
	repo := strings.TrimSuffix(strings.ToLower(cleanRequestPath(rawPath)), "/")
	repo = strings.TrimSuffix(repo, gitReceivePackPath)
	repo = strings.TrimSuffix(repo, ".git")
	return normalizeHostPattern(host) + repo
}

// gateGitPush reads the command list and asks the gate. It returns the body to
// forward, or false after it has answered the client itself.
func (h *Handler) gateGitPush(w http.ResponseWriter, r *http.Request, host string) (io.ReadCloser, bool) {
	prefix := &bytes.Buffer{}
	commands, err := readGitCommands(io.TeeReader(io.LimitReader(r.Body, maxGitCommandBytes), prefix), r.Header.Get("Content-Encoding"))
	forward := gitForwardBody{Reader: io.MultiReader(bytes.NewReader(prefix.Bytes()), r.Body), Closer: r.Body}
	push := GitPush{Host: host, Repository: gitRepositoryKey(host, r.URL.Path), Updates: commands.updates, Unreadable: err != nil}
	// A flush-only body is git's auth probe for large pushes. It updates nothing.
	if !push.Unreadable && len(push.Updates) == 0 {
		return forward, true
	}
	gateCtx, cancel := context.WithTimeout(r.Context(), gitPushGateTimeout)
	decision, gateErr := h.cfg.GitPushGate(gateCtx, push)
	cancel()
	if gateErr != nil {
		h.logger.Warn("git push gate failed", slog.String("host", host), slog.String("repository", push.Repository), slog.Any("error", gateErr))
		drainHeldPush(r.Body)
		http.Error(w, "egress policy unavailable", http.StatusServiceUnavailable)
		return nil, false
	}
	if decision.Allow {
		return forward, true
	}
	h.logger.Info("git push held", slog.String("host", host), slog.String("repository", push.Repository), slog.Int("updates", len(push.Updates)), slog.Bool("unreadable", push.Unreadable))
	drainHeldPush(r.Body)
	if push.Unreadable || !commands.reportStatus {
		w.Header().Set("X-Botbox-Error", "git_push.held")
		http.Error(w, gitReason(decision.summary(push.Updates)), http.StatusForbidden)
		return nil, false
	}
	writeHeldGitPush(w, commands, decision)
	return nil, false
}

type gitForwardBody struct {
	io.Reader
	io.Closer
}

func drainHeldPush(body io.Reader) {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, maxHeldPushDrainBytes))
}

// readGitCommands parses the update-requests of the receive-pack protocol:
// optional shallow lines, then commands up to a flush packet. The first
// command carries the capabilities after a NUL byte. Signed pushes are not
// parsed, because their commands live inside the certificate.
func readGitCommands(body io.Reader, encoding string) (gitCommandList, error) {
	var out gitCommandList
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "identity":
	case "gzip", "x-gzip":
		gz, err := gzip.NewReader(body)
		if err != nil {
			return out, errGitCommands
		}
		defer func() { _ = gz.Close() }()
		body = gz
	default:
		return out, errGitCommands
	}
	reader := bufio.NewReaderSize(io.LimitReader(body, maxGitCommandBytes), 4096)
	first := true
	oidLen := 0
	for {
		line, flush, err := readPktLine(reader)
		if err != nil {
			return gitCommandList{}, err
		}
		if flush {
			return out, nil
		}
		line = strings.TrimSuffix(line, "\n")
		if len(out.updates) == 0 && strings.HasPrefix(line, "shallow ") {
			if !validOID(strings.TrimPrefix(line, "shallow ")) {
				return gitCommandList{}, errGitCommands
			}
			continue
		}
		if strings.HasPrefix(line, "push-cert") {
			return gitCommandList{}, errGitCommands
		}
		if first {
			// receive-pack treats the capability list as optional.
			command, caps, _ := strings.Cut(line, "\x00")
			line = command
			for _, capability := range strings.Fields(caps) {
				switch capability {
				case "report-status", "report-status-v2":
					out.reportStatus = true
				case "side-band-64k":
					out.sideBand = gitPktMax
				case "side-band":
					if out.sideBand == 0 {
						out.sideBand = 1000
					}
				}
			}
			first = false
		}
		update, ok := parseGitCommand(line)
		if !ok || (oidLen != 0 && len(update.OldOID) != oidLen) {
			return gitCommandList{}, errGitCommands
		}
		oidLen = len(update.OldOID)
		out.updates = append(out.updates, update)
		if len(out.updates) > maxGitCommands {
			return gitCommandList{}, errGitCommands
		}
	}
}

func readPktLine(r *bufio.Reader) (string, bool, error) {
	var size [4]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return "", false, errGitCommands
	}
	n, err := strconv.ParseUint(string(size[:]), 16, 16)
	if err != nil {
		return "", false, errGitCommands
	}
	switch {
	case n == 0:
		return "", true, nil
	case n < 5 || n > gitPktMax:
		// 0001-0003 are protocol v2 markers and 0004 is an empty line;
		// receive-pack sends neither in a command list.
		return "", false, errGitCommands
	}
	payload := make([]byte, n-4)
	if _, err := io.ReadFull(r, payload); err != nil {
		return "", false, errGitCommands
	}
	return string(payload), false, nil
}

func parseGitCommand(line string) (GitRefUpdate, bool) {
	parts := strings.SplitN(line, " ", 3)
	if len(parts) != 3 {
		return GitRefUpdate{}, false
	}
	update := GitRefUpdate{OldOID: strings.ToLower(parts[0]), NewOID: strings.ToLower(parts[1]), Ref: parts[2]}
	if !validOID(update.OldOID) || len(update.OldOID) != len(update.NewOID) || !validOID(update.NewOID) {
		return GitRefUpdate{}, false
	}
	if !strings.HasPrefix(update.Ref, "refs/") || len(update.Ref) > 1024 {
		return GitRefUpdate{}, false
	}
	for _, c := range update.Ref {
		if c <= ' ' || c == 0x7f {
			return GitRefUpdate{}, false
		}
	}
	return update, true
}

// validOID accepts SHA-1 and SHA-256 object ids.
func validOID(oid string) bool {
	if len(oid) != 40 && len(oid) != 64 {
		return false
	}
	for _, c := range oid {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

func gitReason(reason string) string {
	reason = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, strings.TrimSpace(reason))
	if reason == "" {
		reason = "bot.Box held this push"
	}
	if len(reason) > 500 {
		reason = reason[:500]
	}
	return reason
}

// writeHeldGitPush answers like a receive-pack whose hook declined every ref,
// so git prints "! [remote rejected] <ref> (<reason>)" and exits non-zero.
func writeHeldGitPush(w http.ResponseWriter, commands gitCommandList, decision GitPushDecision) {
	var report bytes.Buffer
	writePkt(&report, "unpack ok\n")
	for _, update := range commands.updates {
		reason := decision.Reason
		if refReason, ok := decision.Refs[update.Ref]; ok {
			reason = refReason
		}
		writePkt(&report, "ng "+update.Ref+" "+gitReason(reason)+"\n")
	}
	report.WriteString("0000")

	w.Header().Set("Content-Type", "application/x-git-receive-pack-result")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Botbox-Error", "git_push.held")
	w.WriteHeader(http.StatusOK)
	if commands.sideBand == 0 {
		_, _ = w.Write(report.Bytes())
		return
	}
	var out bytes.Buffer
	writeSideBand(&out, 2, []byte(gitReason(decision.summary(commands.updates))+"\n"), commands.sideBand)
	writeSideBand(&out, 1, report.Bytes(), commands.sideBand)
	out.WriteString("0000")
	_, _ = w.Write(out.Bytes())
}

func writePkt(buf *bytes.Buffer, payload string) {
	fmt.Fprintf(buf, "%04x%s", len(payload)+4, payload)
}

// writeSideBand splits data into packets of the size the client accepts:
// 1000 bytes for side-band and 65520 for side-band-64k, header included.
func writeSideBand(buf *bytes.Buffer, band byte, data []byte, max int) {
	chunk := max - 5
	for len(data) > 0 {
		n := min(len(data), chunk)
		fmt.Fprintf(buf, "%04x", n+5)
		buf.WriteByte(band)
		buf.Write(data[:n])
		data = data[n:]
	}
}
