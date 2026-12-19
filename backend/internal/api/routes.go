// SPDX-License-Identifier: AGPL-3.0-only

package api

import (
	"github.com/dunkeltech/botbox/backend/internal/buildruns"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/dunkeltech/botbox/backend/internal/auth"
	"github.com/dunkeltech/botbox/backend/internal/authbroker"
	"github.com/dunkeltech/botbox/backend/internal/codexplan"
	"github.com/dunkeltech/botbox/backend/internal/compute"
	"github.com/dunkeltech/botbox/backend/internal/compute/vncrelay"
	"github.com/dunkeltech/botbox/backend/internal/gen/db"
	"github.com/dunkeltech/botbox/backend/internal/llmendpoints"
	"github.com/dunkeltech/botbox/backend/internal/mcpproxy"
	"github.com/dunkeltech/botbox/backend/internal/sandboxaccess"
	"github.com/dunkeltech/botbox/backend/internal/secrets"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type server struct {
	buildRuns                 *buildruns.Engine
	chatRL                    *auth.RateLimiter
	chatEvents                ChatEvents
	turnQueue                 TurnQueue
	logger                    *slog.Logger
	pool                      *pgxpool.Pool
	queries                   *db.Queries
	jwt                       *auth.JWTService
	authProvider              auth.Provider
	argon2                    auth.Argon2Params
	setup                     *auth.SetupManager
	setupRL                   *auth.RateLimiter
	loginIPRL                 *auth.RateLimiter
	loginEmailRL              *auth.RateLimiter
	refreshRL                 *auth.RateLimiter
	compute                   compute.Driver
	authBroker                authbroker.Client
	ticketSigner              *vncrelay.Signer
	keyRing                   *secrets.KeyRing
	watchersMu                sync.RWMutex
	watchers                  map[uuid.UUID]map[uuid.UUID]watcherEntry
	cookieSecure              bool
	publicBaseURL             string
	trustedProxies            []netip.Prefix
	loginLockoutThreshold     int
	loginLockoutDuration      time.Duration
	egressAckTimeout          time.Duration
	defaultSandboxIdleTimeout time.Duration
	maxRunningSandboxes       int
	maxSandboxMemoryMiB       int
	mcpUpstreamClient         *mcpproxy.UpstreamClient
	llmEndpointClient         *http.Client
	llmEndpointLoopbackAlias  string
	codexPlan                 *codexplan.Service
	codexPairRL               *auth.RateLimiter
	sandboxStreams            *sandboxaccess.StreamRegistry
	sandboxRevoker            SandboxGrantEvents
	now                       func() time.Time
}

func newServer(cfg Config, logger *slog.Logger) *server {
	now := cfg.Now
	if now == nil {
		now = time.Now
	}

	params := cfg.Argon2Params
	if params == (auth.Argon2Params{}) {
		params = auth.DefaultArgon2Params()
	}

	jwtSvc := cfg.JWT
	if jwtSvc == nil {
		if key, err := auth.GenerateEd25519Key(); err == nil {
			if svc, svcErr := auth.NewJWTService(key, auth.DefaultAccessTokenTTL, now); svcErr == nil {
				jwtSvc = svc
			}
		} else {
			logger.Error("failed to initialize fallback jwt signer", "err", err)
		}
	}

	var queries *db.Queries
	if cfg.Pool != nil {
		queries = db.New(cfg.Pool)
	}

	authProvider := cfg.AuthProvider
	if authProvider == nil && queries != nil && jwtSvc != nil {
		lp, err := auth.NewLocalProvider(&pgUserStore{queries: queries, now: now}, jwtSvc, params)
		if err != nil {
			logger.Error("failed to initialize local auth provider", "err", err)
		} else {
			authProvider = lp
		}
	}

	setupRL := cfg.SetupRateLimiter
	if setupRL == nil {
		setupRL = auth.NewRateLimiter(10, 15*time.Minute, now)
	}
	loginIPRL := cfg.LoginIPRateLimiter
	if loginIPRL == nil {
		loginIPRL = auth.NewRateLimiter(20, time.Minute, now)
	}
	loginEmailRL := cfg.LoginEmailRateLimiter
	if loginEmailRL == nil {
		loginEmailRL = auth.NewRateLimiter(10, 15*time.Minute, now)
	}
	refreshRL := cfg.RefreshRateLimiter
	if refreshRL == nil {
		refreshRL = auth.NewRateLimiter(30, time.Minute, now)
	}

	computeDrv := cfg.Compute
	if computeDrv == nil {
		if memDrv, err := compute.NewMemoryDriver(); err != nil {
			logger.Error("failed to initialize fallback memory compute driver", "err", err)
		} else {
			computeDrv = memDrv
		}
	}

	ticketSigner := cfg.TicketSigner
	if ticketSigner == nil {
		ticketSigner = mustEphemeralTicketSigner()
	}

	keyRing := cfg.KeyRing
	if keyRing == nil {
		keyRing = mustEphemeralKeyRing(logger)
	}

	chatRL := cfg.ChatRateLimiter
	if chatRL == nil {
		chatRL = auth.NewRateLimiter(30, time.Minute, now)
	}
	egressAckTimeout := cfg.EgressAckTimeout
	if egressAckTimeout <= 0 {
		egressAckTimeout = 1500 * time.Millisecond
	}
	lockoutThreshold := cfg.LoginLockoutThreshold
	if lockoutThreshold <= 0 {
		lockoutThreshold = 5
	}
	lockoutDuration := cfg.LoginLockoutDuration
	if lockoutDuration <= 0 {
		lockoutDuration = 15 * time.Minute
	}
	codexPairRL := auth.NewRateLimiter(30, time.Minute, now)
	sandboxRevoker := cfg.SandboxRevoker
	if sandboxRevoker == nil {
		if r, ok := cfg.TurnQueue.(SandboxGrantEvents); ok {
			sandboxRevoker = r
		}
	}
	llmEndpointClient := cfg.LLMEndpointClient
	if llmEndpointClient == nil {
		llmEndpointClient = llmendpoints.NewHTTPClient(nil, nil, llmEndpointModelsTimeout, llmEndpointModelsTimeout)
	}
	srv := &server{
		chatRL:                    chatRL,
		chatEvents:                cfg.ChatEvents,
		turnQueue:                 cfg.TurnQueue,
		logger:                    logger,
		pool:                      cfg.Pool,
		queries:                   queries,
		jwt:                       jwtSvc,
		authProvider:              authProvider,
		argon2:                    params,
		setup:                     cfg.Setup,
		setupRL:                   setupRL,
		loginIPRL:                 loginIPRL,
		loginEmailRL:              loginEmailRL,
		refreshRL:                 refreshRL,
		compute:                   computeDrv,
		authBroker:                cfg.AuthBroker,
		ticketSigner:              ticketSigner,
		keyRing:                   keyRing,
		watchers:                  make(map[uuid.UUID]map[uuid.UUID]watcherEntry),
		cookieSecure:              cfg.CookieSecure,
		publicBaseURL:             cfg.PublicBaseURL,
		trustedProxies:            append([]netip.Prefix(nil), cfg.TrustedProxyCIDRs...),
		loginLockoutThreshold:     lockoutThreshold,
		loginLockoutDuration:      lockoutDuration,
		egressAckTimeout:          egressAckTimeout,
		defaultSandboxIdleTimeout: cfg.DefaultSandboxIdleTimeout,
		maxRunningSandboxes:       cfg.MaxRunningSandboxes,
		maxSandboxMemoryMiB:       cfg.MaxSandboxMemoryMiB,
		mcpUpstreamClient:         cfg.MCPUpstream,
		llmEndpointClient:         llmEndpointClient,
		llmEndpointLoopbackAlias:  strings.TrimSpace(cfg.LLMEndpointLoopbackAlias),
		codexPlan:                 codexplan.NewService(cfg.Pool, keyRing, cfg.CodexPlanOAuth, now),
		codexPairRL:               codexPairRL,
		sandboxStreams:            cfg.SandboxStreams,
		sandboxRevoker:            sandboxRevoker,
		now:                       now,
	}
	srv.buildRuns = cfg.BuildRuns
	if srv.buildRuns == nil {
		srv.buildRuns = &buildruns.Engine{Pool: cfg.Pool, Ring: keyRing, Queue: cfg.TurnQueue, Hosts: cfg.BuildHosts, Signal: srv.signalConversation, Now: now, Logger: logger}
	}
	return srv
}

func (s *server) mountRoutes(r chi.Router) {
	r.With(s.requireCSRF).Post("/api/codex-plan/pairing/complete", s.handleCompleteCodexPlan)

	// First-run setup wizard (returns 404 permanently once users exist).
	r.Group(func(r chi.Router) {
		r.Use(s.requireCSRF)
		r.Get("/api/setup/status", s.handleSetupStatus)
		r.Post("/api/setup/complete", s.handleSetupComplete)
	})

	// Unauthenticated / token-cookie auth endpoints.
	r.Group(func(r chi.Router) {
		r.Use(s.requireCSRF)
		r.Post("/api/auth/login", s.handleLogin)
		r.Post("/api/auth/refresh", s.handleRefresh)
		r.Post("/api/auth/logout", s.handleLogout)
		r.Get("/api/invitations/{token}", s.handlePreviewInvitation)
		r.Post("/api/invitations/{token}/accept", s.handleAcceptInvitation)
	})

	// Authenticated control-plane routes.
	r.Group(func(r chi.Router) {
		r.Use(s.requireCSRF)
		r.Use(s.requireAuth)

		r.Get("/api/auth/me", s.handleGetMe)

		r.Get("/api/workspaces", s.handleListWorkspaces)
		r.Post("/api/workspaces", s.handleCreateWorkspace)

		r.Route("/api/workspaces/{workspaceID}", func(r chi.Router) {
			r.Get("/", s.handleGetWorkspace)
			r.Patch("/", s.handleUpdateWorkspace)
			r.Delete("/", s.handleDeleteWorkspace)
			r.Get("/gitlab-instances", s.handleListGitLabInstances)
			r.Get("/bots/{botID}/gitlab-instances", s.handleListBotGitLabInstances)
			r.Put("/bots/{botID}/gitlab-instances", s.handleSetBotGitLabInstances)
			r.Post("/gitlab-instances", s.handleCreateGitLabInstance)
			r.Delete("/gitlab-instances", s.handleDeleteGitLabInstance)
			r.Get("/gitea-instances", s.handleListGiteaInstances)
			r.Get("/bots/{botID}/gitea-instances", s.handleListBotGiteaInstances)
			r.Put("/bots/{botID}/gitea-instances", s.handleSetBotGiteaInstances)
			r.Post("/gitea-instances", s.handleCreateGiteaInstance)
			r.Delete("/gitea-instances", s.handleDeleteGiteaInstance)

			r.Get("/members", s.handleListMembers)
			r.Patch("/members/{userID}", s.handleUpdateMemberRole)
			r.Delete("/members/{userID}", s.handleRemoveMember)

			r.Get("/invitations", s.handleListInvitations)
			r.Post("/invitations", s.handleCreateInvitation)
			r.Delete("/invitations/{invitationID}", s.handleRevokeInvitation)

			r.Get("/budgets", s.handleBudgetSummary)
			r.Put("/budgets", s.handleSetBudget)
			r.Delete("/budgets", s.handleDeleteBudget)
			r.Put("/subscription-budget-policy", s.handleSetSubscriptionBudgetPolicy)
			r.Get("/subscription-usage/unresolved", s.handleListUnresolvedSubscriptionUsage)
			r.Post("/subscription-usage/{requestID}/reconcile", s.handleReconcileSubscriptionUsage)
			r.Get("/model-prices", s.handleListModelPrices)
			r.Put("/model-prices", s.handleSetModelPrice)
			r.Get("/conversations", s.handleListDMs)
			r.Post("/bots/{botID}/dm", s.handleOpenDM)
			r.Get("/bots/{botID}/chats", s.handleListBotChats)
			r.Post("/bots/{botID}/chats", s.handleCreateBotChat)
			r.Patch("/bots/{botID}/chats/{conversationID}", s.handleUpdateBotChat)
			r.Get("/conversations/{conversationID}/messages", s.handleChatHistory)
			r.Post("/conversations/{conversationID}/messages", s.handleSendChat)
			r.Post("/conversations/{conversationID}/attachments", s.handleUploadChatAttachment)
			r.Get("/conversations/{conversationID}/attachments/{attachmentID}", s.handleGetChatAttachment)
			r.Delete("/conversations/{conversationID}/attachments/{attachmentID}", s.handleDeleteChatAttachment)
			r.Post("/conversations/{conversationID}/turns/{turnID}/stop", s.handleStopChatTurn)
			r.Post("/conversations/{conversationID}/turns/{turnID}/force-stop", s.handleForceStopChatTurn)
			r.Delete("/conversations/{conversationID}/bots/{botID}/session", s.handleResetBotSession)
			r.Get("/conversations/{conversationID}/bots/{botID}/context-usage", s.handleContextUsage)
			r.Get("/conversations/{conversationID}/messages/{messageID}/tool-image", s.handleChatToolImage)
			r.Get("/groups", s.handleListGroups)
			r.Post("/groups", s.handleCreateGroup)
			r.Get("/groups/{groupID}", s.handleGetGroup)
			r.Patch("/groups/{groupID}", s.handleUpdateGroup)
			r.Delete("/groups/{groupID}", s.handleDeleteGroup)
			r.Post("/groups/{groupID}/members", s.handleAddGroupMembers)
			r.Get("/groups/{groupID}/messages", s.handleListGroupMessages)
			r.Post("/groups/{groupID}/messages", s.handleSendGroupMessage)
			r.Post("/groups/{groupID}/attachments", s.handleUploadGroupAttachment)
			r.Get("/groups/{groupID}/attachments/{attachmentID}", s.handleGetGroupAttachment)
			r.Delete("/groups/{groupID}/attachments/{attachmentID}", s.handleDeleteGroupAttachment)
			r.Post("/groups/{groupID}/turns/{turnID}/stop", s.handleStopGroupTurn)
			r.Post("/groups/{groupID}/turns/{turnID}/force-stop", s.handleForceStopGroupTurn)
			r.Get("/groups/{groupID}/messages/{messageID}/tool-image", s.handleGroupToolImage)
			r.Post("/groups/{groupID}/read", s.handleMarkGroupRead)
			r.Get("/approvals", s.handleListApprovals)
			r.Post("/approvals/{approvalID}/decision", s.handleDecideApproval)
			r.Post("/secret-requests/{requestID}/fulfill", s.handleFulfillSecretRequest)
			r.Post("/secret-requests/{requestID}/deny", s.handleDenySecretRequest)
			r.Post("/secret-requests/{requestID}/broker-takeover/start", s.handleStartBrokerTakeover)
			r.Get("/secret-requests/{requestID}/broker-takeover/frame", s.handleBrokerTakeoverFrame)
			r.Post("/secret-requests/{requestID}/broker-takeover/input", s.handleBrokerTakeoverInput)
			r.Post("/secret-requests/{requestID}/broker-takeover/complete", s.handleCompleteBrokerTakeover)
			r.Get("/notifications", s.handleListNotifications)
			r.Post("/notifications/read", s.handleMarkNotificationsRead)
			r.Post("/notifications/{notificationID}/read", s.handleMarkNotificationRead)
			r.Get("/bots", s.handleListBots)
			r.Post("/bots", s.handleCreateBot)
			r.Get("/bots/{botID}/runtime", s.handleBotRuntime)
			r.Put("/bots/{botID}/runtime", s.handleBotRuntime)
			r.Post("/bots/{botID}/runtime/force-stop", s.handleForceStopBotRuntimeTurn)
			r.Get("/bots/{botID}", s.handleGetBot)
			r.Patch("/bots/{botID}", s.handleUpdateBot)
			r.Delete("/bots/{botID}", s.handleDeleteBot)

			r.Get("/bots/{botID}/environment", s.handleGetBotEnvironment)
			r.Post("/bots/{botID}/environment/start", s.handleStartBotEnvironment)
			r.Post("/bots/{botID}/environment/stop", s.handleStopBotEnvironment)
			r.Post("/bots/{botID}/environment/restart", s.handleRestartBotEnvironment)
			r.Post("/bots/{botID}/control/take", s.handleTakeBotControl)
			r.Post("/bots/{botID}/control/release", s.handleReleaseBotControl)
			r.Get("/bots/{botID}/desktop-actions", s.handleListDesktopActions)
			r.Get("/bots/{botID}/desktop-actions/{actionID}/screenshot", s.handleGetDesktopActionScreenshot)
			r.Post("/bots/{botID}/vnc-ticket", s.handleCreateVNCTicket)
			r.Post("/bots/{botID}/terminal/exec", s.handleExecBotTerminal)
			r.Get("/bots/{botID}/files", s.handleListBotFiles)
			r.Get("/bots/{botID}/files/content", s.handleReadBotFile)
			r.Put("/bots/{botID}/files/content", s.handleWriteBotFile)
			r.Get("/bots/{botID}/git/repos", s.handleListBotGitRepos)
			r.Get("/bots/{botID}/git/changes", s.handleGetBotGitChanges)

			r.Get("/secrets", s.handleListWorkspaceSecrets)
			r.Post("/secrets", s.handleCreateWorkspaceSecret)
			r.Put("/secrets/{secretID}", s.handleUpdateWorkspaceSecret)
			r.Delete("/secrets/{secretID}", s.handleDeleteWorkspaceSecret)

			r.Get("/bots/{botID}/codex-plan", s.handleGetCodexPlan)
			r.Post("/bots/{botID}/codex-plan/pairing", s.handleStartCodexPlan)
			r.Delete("/bots/{botID}/codex-plan", s.handleDisconnectCodexPlan)
			r.Get("/bots/{botID}/secrets", s.handleListBotSecrets)
			r.Post("/bots/{botID}/secrets", s.handleCreateBotSecret)
			r.Put("/bots/{botID}/secrets/{secretID}", s.handleUpdateBotSecret)
			r.Delete("/bots/{botID}/secrets/{secretID}", s.handleDeleteBotSecret)

			r.Get("/bots/{botID}/egress", s.handleGetBotEgressPolicy)
			r.Patch("/bots/{botID}/egress", s.handleUpdateBotEgressPolicy)
			r.Get("/bots/{botID}/egress/logs", s.handleListBotEgressLogs)

			r.Get("/llm-endpoints", s.handleListLLMEndpoints)
			r.Post("/llm-endpoints", s.handleCreateLLMEndpoint)
			r.Patch("/llm-endpoints/{endpointID}", s.handleUpdateLLMEndpoint)
			r.Delete("/llm-endpoints/{endpointID}", s.handleDeleteLLMEndpoint)
			r.Get("/llm-endpoints/{endpointID}/models", s.handleListLLMEndpointModels)

			r.Get("/mcp-servers", s.handleListMCPServers)
			r.Post("/mcp-servers", s.handleCreateMCPServer)
			r.Patch("/mcp-servers/{serverID}", s.handleUpdateMCPServer)
			r.Delete("/mcp-servers/{serverID}", s.handleDeleteMCPServer)
			r.Post("/mcp-servers/{serverID}/sync", s.handleSyncMCPServer)

			r.Get("/audit-logs", s.handleListWorkspaceAuditLogs)

			r.Get("/sandbox-grants", s.handleListSandboxHTTPGrants)
			r.Post("/sandbox-grants", s.handleCreateSandboxHTTPGrant)
			r.Delete("/sandbox-grants/{grantID}", s.handleDeleteSandboxHTTPGrant)

			r.Get("/guardrails", s.handleGetWorkspaceGuardrails)
			r.Put("/guardrails/policy", s.handleUpdateWorkspaceGuardrailPolicy)
			r.Post("/guardrails/rules", s.handleCreateWorkspaceGuardrailRule)
			r.Patch("/guardrails/rules/{ruleID}", s.handleUpdateWorkspaceGuardrailRule)
			r.Delete("/guardrails/rules/{ruleID}", s.handleDeleteWorkspaceGuardrailRule)
			r.Post("/guardrails/test", s.handleTestWorkspaceGuardrailRule)
			r.Get("/guardrails/events", s.handleListWorkspaceGuardrailEvents)

			r.Get("/bots/{botID}/mcp", s.handleGetBotMCP)
			r.Put("/bots/{botID}/mcp/{serverID}", s.handleUpdateBotMCPServer)
			r.Get("/bots/{botID}/mcp/logs", s.handleListBotMCPLogs)

			r.Get("/build-lines", s.handleListBuildLines)
			r.Post("/build-lines", s.handleCreateBuildLine)
			r.Get("/build-lines/{lineID}", s.handleGetBuildLine)
			r.Get("/build-lines/{lineID}/issues", s.handleListBuildLineIssues)
			r.Post("/build-lines/{lineID}/runs", s.handleStartBuildRun)
			r.Get("/build-runs", s.handleListBuildRuns)
			r.Get("/build-runs/{runID}", s.handleGetBuildRun)
			r.Post("/build-runs/{runID}/cancel", s.handleCancelBuildRun)
			r.Post("/build-runs/{runID}/resume", s.handleResumeBuildRun)
			r.Post("/build-runs/{runID}/questions/{questionID}/answer", s.handleAnswerBuildRunQuestion)
			r.Post("/build-runs/{runID}/decisions/{decisionID}", s.handleDecideBuildRun)
			r.Put("/build-lines/{lineID}", s.handleUpdateBuildLine)
			r.Delete("/build-lines/{lineID}", s.handleDeleteBuildLine)

			r.Get("/role-templates", s.handleListRoleTemplates)
			r.Post("/role-templates", s.handleCreateRoleTemplate)
			r.Patch("/role-templates/{templateID}", s.handleUpdateRoleTemplate)
			r.Delete("/role-templates/{templateID}", s.handleDeleteRoleTemplate)
			r.Post("/role-templates/{templateID}/assignments", s.handleAssignRoleTemplate)

			r.Get("/knowledge", s.handleListKnowledge)
			r.Post("/knowledge", s.handleCreateKnowledgeEntry)
			r.Put("/knowledge/policy", s.handleUpdateKnowledgePolicy)
			r.Get("/knowledge/suggestions", s.handleListKnowledgeSuggestions)
			r.Post("/knowledge/suggestions/{suggestionID}/approve", s.handleApproveKnowledgeSuggestion)
			r.Post("/knowledge/suggestions/{suggestionID}/decline", s.handleDeclineKnowledgeSuggestion)
			r.Post("/knowledge/suggestions/{suggestionID}/undo", s.handleUndoKnowledgeSuggestion)
			r.Get("/knowledge/{entryID}", s.handleGetKnowledgeEntry)
			r.Patch("/knowledge/{entryID}", s.handleUpdateKnowledgeEntry)
			r.Delete("/knowledge/{entryID}", s.handleDeleteKnowledgeEntry)
			r.Get("/knowledge/{entryID}/revisions/{version}", s.handleGetKnowledgeRevision)
			r.Post("/knowledge/{entryID}/restore", s.handleRestoreKnowledgeEntry)

			r.Get("/bots/{botID}/memories", s.handleListBotMemories)
			r.Post("/bots/{botID}/memories", s.handleCreateBotMemory)
			r.Delete("/bots/{botID}/memories", s.handleClearBotMemories)
			r.Put("/bots/{botID}/memories/policy", s.handleUpdateBotMemoryPolicy)
			r.Patch("/bots/{botID}/memories/{memoryID}", s.handleUpdateBotMemory)
			r.Delete("/bots/{botID}/memories/{memoryID}", s.handleDeleteBotMemory)
		})
	})
}

func (s *server) ensureDB(w http.ResponseWriter) bool {
	if s.pool == nil || s.queries == nil {
		writeError(w, s.logger, http.StatusServiceUnavailable, "dependency_unavailable", "database connection is unavailable")
		return false
	}
	return true
}
