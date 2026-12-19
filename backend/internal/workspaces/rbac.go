// SPDX-License-Identifier: AGPL-3.0-only

package workspaces

// Role represents a member's authorization level inside a workspace.
type Role string

const (
	// RoleOwner grants full control over a workspace, including membership,
	// billing, and destructive operations.
	RoleOwner Role = "owner"
	// RoleAdmin grants operational control over members, invitations, and all bots.
	RoleAdmin Role = "admin"
	// RoleMember allows participating in chat and creating or managing own bots.
	RoleMember Role = "member"
	// RoleViewer grants read-only visibility inside a workspace.
	RoleViewer Role = "viewer"
)

// Action identifies an operation protected by workspace RBAC.
type Action string

const (
	// ActionViewWorkspace allows reading workspace metadata, members, and bots.
	ActionViewWorkspace Action = "view_workspace"
	// ActionManageWorkspace allows owner-level workspace lifecycle changes.
	ActionManageWorkspace Action = "manage_workspace"
	// ActionManageGitLabInstances allows registering and removing trusted GitLab origins.
	ActionManageGitLabInstances Action = "manage_gitlab_instances"
	// ActionManageGiteaInstances allows registering and removing trusted Gitea origins.
	ActionManageGiteaInstances Action = "manage_gitea_instances"
	// ActionManageMCPServers allows registering, syncing, and removing workspace MCP servers.
	ActionManageMCPServers Action = "manage_mcp_servers"
	// ActionManageLLMEndpoints allows registering, changing, and removing
	// workspace OpenAI-compatible model endpoints. Endpoints may point at
	// private addresses, so only owners and admins decide them (ADR-0059).
	ActionManageLLMEndpoints Action = "manage_llm_endpoints"
	// ActionManageGuardrails allows configuring workspace LLM proxy guardrail policies and rules.
	ActionManageGuardrails Action = "manage_guardrails"
	// ActionManageSandboxGrants allows creating, listing, and revoking inter-sandbox HTTP grants.
	ActionManageSandboxGrants Action = "manage_sandbox_grants"
	// ActionWriteKnowledge allows writing workspace knowledge and deciding
	// suggestions from bots.
	ActionWriteKnowledge Action = "write_knowledge"
	// ActionManageKnowledge allows changing always-in-context entries, the bot
	// policy, and deleting entries of others. An always entry works like an
	// instruction to every bot, and members manage only their own (ADR-0068).
	ActionManageKnowledge Action = "manage_knowledge"
	// ActionManageRoleTemplates allows creating, changing, and deleting role
	// templates. A change reaches every bot with the template, also bots of
	// other people, and members manage only their own (ADR-0069).
	ActionManageRoleTemplates Action = "manage_role_templates"
	// ActionCreateBuildLine allows creating a build line. Each named bot needs
	// ActionManageBot as well (ADR-0070).
	ActionCreateBuildLine Action = "create_build_line"
	// ActionManageBuildLine allows changing or deleting an existing build line.
	ActionManageBuildLine Action = "manage_build_line"
	// ActionViewAuditLog allows reading workspace security and operational audit logs.
	ActionViewAuditLog Action = "view_audit_log"
	// ActionManageMembers allows changing or removing workspace memberships.
	ActionManageMembers Action = "manage_members"
	// ActionManageInvitations allows viewing, creating, and revoking invitations.
	ActionManageInvitations Action = "manage_invitations"
	// ActionCreateBot allows registering a new bot in the workspace.
	ActionCreateBot Action = "create_bot"
	// ActionManageBot allows updating or deleting an existing bot.
	ActionManageBot Action = "manage_bot"
	// ActionManageBotSecrets allows writing or rotating bot credentials and secrets.
	// #nosec G101 -- RBAC action identifier constant, not a credential.
	ActionManageBotSecrets Action = "manage_bot_secrets"
	// ActionFulfillSecretRequest allows fulfilling or denying an in-chat secret request.
	// #nosec G101 -- RBAC action identifier constant, not a credential.
	ActionFulfillSecretRequest Action = "fulfill_secret_request"
)

// ValidRole reports whether role is one of the supported workspace roles.
func ValidRole(role string) bool {
	switch Role(role) {
	case RoleOwner, RoleAdmin, RoleMember, RoleViewer:
		return true
	default:
		return false
	}
}

// ParseRole converts a string into a typed Role if valid.
func ParseRole(role string) (Role, bool) {
	if !ValidRole(role) {
		return "", false
	}
	return Role(role), true
}

// Can evaluates whether a member with role may perform action on a resource.
// For mutations of a bot or a build line, isBotOwner indicates whether the caller
// created it.
func Can(role Role, action Action, isBotOwner bool) bool {
	if !ValidRole(string(role)) {
		return false
	}

	switch action {
	case ActionViewWorkspace:
		return true
	case ActionManageWorkspace:
		return role == RoleOwner
	case ActionManageMembers, ActionManageInvitations, ActionManageGitLabInstances, ActionManageGiteaInstances, ActionManageMCPServers, ActionManageLLMEndpoints, ActionManageGuardrails, ActionManageSandboxGrants, ActionManageKnowledge, ActionManageRoleTemplates, ActionViewAuditLog:
		return role == RoleOwner || role == RoleAdmin
	case ActionCreateBot, ActionCreateBuildLine, ActionFulfillSecretRequest, ActionWriteKnowledge:
		return role == RoleOwner || role == RoleAdmin || role == RoleMember
	case ActionManageBot, ActionManageBotSecrets, ActionManageBuildLine:
		if role == RoleOwner || role == RoleAdmin {
			return true
		}
		return role == RoleMember && isBotOwner
	default:
		return false
	}
}

// CanAssignRole reports whether an actor with actorRole may assign targetRole
// to a member or invitation without escalating beyond their own privilege tier.
func CanAssignRole(actorRole, targetRole Role) bool {
	if !ValidRole(string(actorRole)) || !ValidRole(string(targetRole)) {
		return false
	}
	switch actorRole {
	case RoleOwner:
		return true
	case RoleAdmin:
		return targetRole == RoleMember || targetRole == RoleViewer
	default:
		return false
	}
}

// CanModifyMember reports whether an actor may change or remove a member who
// currently holds currentTargetRole.
func CanModifyMember(actorRole, currentTargetRole Role) bool {
	if !ValidRole(string(actorRole)) || !ValidRole(string(currentTargetRole)) {
		return false
	}
	switch actorRole {
	case RoleOwner:
		return true
	case RoleAdmin:
		return currentTargetRole == RoleMember || currentTargetRole == RoleViewer
	default:
		return false
	}
}

// CanEditMemberRoleDescription reports whether an actor may set, edit, or remove
// a human member's free-form role description. Owners may edit any member, admins
// may edit members, viewers, and themselves, members may edit their own role, and
// viewers are strictly read-only.
func CanEditMemberRoleDescription(actorRole, currentTargetRole Role, isSelf bool) bool {
	if !ValidRole(string(actorRole)) || !ValidRole(string(currentTargetRole)) {
		return false
	}
	switch actorRole {
	case RoleOwner:
		return true
	case RoleAdmin:
		return isSelf || currentTargetRole == RoleMember || currentTargetRole == RoleViewer
	case RoleMember:
		return isSelf
	default:
		return false
	}
}
