// SPDX-License-Identifier: AGPL-3.0-only

package agent

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"

	"github.com/dunkeltech/botbox/backend/internal/chatattachments"
	agentv1 "github.com/dunkeltech/botbox/backend/internal/gen/proto/agent/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type resolvedCLIImage struct {
	stagedPath string
	llmPath    string
	llmMIME    string
	llmData    []byte
}

func prepareCLIImages(homeDir, cli string, reqImages []*agentv1.CLIImage, summary bool) ([]resolvedCLIImage, func(), error) {
	noop := func() {}
	if len(reqImages) == 0 {
		return nil, noop, nil
	}
	if summary {
		return nil, noop, status.Error(codes.InvalidArgument, "summary runs cannot include images")
	}
	if len(reqImages) > chatattachments.MaxAttachmentsPerMessage {
		return nil, noop, status.Error(codes.InvalidArgument, "too many CLI image attachments")
	}

	attachmentsRoot, err := ResolveHomePath(homeDir, chatattachments.StagedRelDir)
	if err != nil {
		return nil, noop, err
	}

	var tempDir string
	cleanup := func() {
		if tempDir != "" {
			_ = os.RemoveAll(tempDir)
		}
	}

	resolved := make([]resolvedCLIImage, 0, len(reqImages))
	for _, img := range reqImages {
		if img == nil || strings.TrimSpace(img.Path) == "" {
			cleanup()
			return nil, noop, status.Error(codes.InvalidArgument, "CLI image path is required")
		}
		targetPath, err := ResolveHomePath(homeDir, img.Path)
		if err != nil {
			cleanup()
			return nil, noop, err
		}
		if targetPath == attachmentsRoot || !isWithinBase(attachmentsRoot, targetPath) {
			cleanup()
			return nil, noop, status.Error(codes.PermissionDenied, "CLI image path must stay within attachments directory")
		}
		info, err := os.Stat(targetPath)
		if err != nil || info.IsDir() || info.Size() > chatattachments.MaxAttachmentBytes {
			cleanup()
			return nil, noop, status.Error(codes.InvalidArgument, "CLI image file is missing or too large")
		}
		//nolint:gosec // targetPath is strictly confined under attachmentsRoot
		raw, err := os.ReadFile(targetPath)
		if err != nil {
			cleanup()
			return nil, noop, status.Error(codes.InvalidArgument, "failed to read CLI image")
		}
		imgInfo, err := chatattachments.DetectAndInspect(raw)
		if err != nil {
			cleanup()
			return nil, noop, status.Error(codes.InvalidArgument, "invalid CLI image payload")
		}
		llmData, llmMIME, err := chatattachments.PrepareForLLM(raw, imgInfo.MIME)
		if err != nil {
			cleanup()
			return nil, noop, status.Error(codes.InvalidArgument, "failed to prepare CLI image")
		}
		llmPath := targetPath
		if (cli == "codex" || cli == "pi") && !bytes.Equal(llmData, raw) {
			if tempDir == "" {
				tempDir, err = os.MkdirTemp("", "botbox-llm-img-")
				if err != nil {
					cleanup()
					return nil, noop, status.Error(codes.Internal, "cannot prepare temporary image directory")
				}
			}
			ext := chatattachments.ExtensionForMIME(llmMIME)
			if ext == "" {
				ext = ".jpg"
			}
			base := strings.TrimSuffix(filepath.Base(targetPath), filepath.Ext(targetPath))
			llmPath = filepath.Join(tempDir, base+ext)
			if err := os.WriteFile(llmPath, llmData, 0o600); err != nil { // #nosec G703 -- tempDir created by os.MkdirTemp
				cleanup()
				return nil, noop, status.Error(codes.Internal, "cannot write temporary CLI image")
			}
		}
		resolved = append(resolved, resolvedCLIImage{
			stagedPath: targetPath,
			llmPath:    llmPath,
			llmMIME:    llmMIME,
			llmData:    llmData,
		})
	}
	return resolved, cleanup, nil
}

func claudeUserStreamInput(prompt string, images []resolvedCLIImage) ([]byte, error) {
	if len(images) == 0 {
		data, err := jsonMarshalLine(map[string]any{
			"type": "user",
			"message": map[string]string{
				"role":    "user",
				"content": prompt,
			},
		})
		return data, err
	}
	blocks := make([]any, 0, len(images)+1)
	blocks = append(blocks, map[string]any{
		"type": "text",
		"text": prompt,
	})
	for _, img := range images {
		blocks = append(blocks, map[string]any{
			"type": "image",
			"source": map[string]string{
				"type":       "base64",
				"media_type": img.llmMIME,
				"data":       base64.StdEncoding.EncodeToString(img.llmData),
			},
		})
	}
	return jsonMarshalLine(map[string]any{
		"type": "user",
		"message": map[string]any{
			"role":    "user",
			"content": blocks,
		},
	})
}
