// Package workspaces lets more than one user share the same ledger — the
// family/UMKM case (docs/business-rules.md). A workspace is what
// accounts/categories/transactions actually belong to (internal/ledger);
// a user can be a member of more than one. Every brand-new user gets
// exactly one workspace automatically at registration (their personal one)
// so solo use needs nothing extra — sharing is opt-in via an invite.
package workspaces

import (
	"context"
	"time"
)

// Role is a member's permission level within one workspace. Deliberately
// just two: Owner is whoever created the workspace — permanent for v1, no
// ownership transfer, no removing an owner — and can invite/remove members
// and rename the workspace; Member can read/write ledger data but cannot
// manage membership.
type Role string

const (
	RoleOwner  Role = "owner"
	RoleMember Role = "member"
)

type Workspace struct {
	ID        string
	Name      string
	CreatedAt time.Time
}

type Member struct {
	WorkspaceID string
	UserID      string
	Role        Role
	CreatedAt   time.Time
}

// MemberWithUser is a Member plus enough of the user's own profile to show
// in a member list, without every caller having to join against users
// separately.
type MemberWithUser struct {
	Member
	Phone       string
	Email       string // "" when the user has none
	DisplayName string
}

// WorkspaceWithRole is one workspace plus the calling user's role in it —
// what ListWorkspacesForUser returns, since a workspace switcher needs both.
type WorkspaceWithRole struct {
	Workspace
	Role Role
}

// Invite is a pending (or already-used) invitation to join a workspace,
// addressed to a phone number (E.164). The invitee sees it in the app once
// signed in with that number (their identity, proven over WhatsApp at
// signup) and accepts it there; nothing is sent to them.
type Invite struct {
	ID            string
	WorkspaceID   string
	WorkspaceName string // filled by listings only
	Phone         string
	InvitedBy     string
	ExpiresAt     time.Time
	AcceptedAt    *time.Time
	CreatedAt     time.Time
}

// WorkspaceStore persists workspaces themselves.
type WorkspaceStore interface {
	Create(ctx context.Context, w Workspace) (Workspace, error)
	GetByID(ctx context.Context, id string) (Workspace, error)
	UpdateName(ctx context.Context, id, name string) (Workspace, error)
	// Delete removes a workspace outright — only ever called for one whose
	// sole member is about to have their own account deleted (see
	// Service.RemoveUserFromAllWorkspaces). Its ledger data cascades away
	// with it (ON DELETE CASCADE on workspace_id, migrations/0005).
	Delete(ctx context.Context, id string) error
}

// MemberStore persists workspace membership.
type MemberStore interface {
	Add(ctx context.Context, m Member) error
	Remove(ctx context.Context, workspaceID, userID string) error
	Get(ctx context.Context, workspaceID, userID string) (Member, error)
	ListForWorkspace(ctx context.Context, workspaceID string) ([]MemberWithUser, error)
	ListForUser(ctx context.Context, userID string) ([]WorkspaceWithRole, error)
}

// InviteStore persists workspace invites.
type InviteStore interface {
	// Create inserts i, or, when an unused unexpired invite for the same
	// workspace and phone exists, extends that one to i.ExpiresAt and
	// returns it, so re-inviting never piles up duplicates.
	Create(ctx context.Context, i Invite) (Invite, error)
	// ListPendingForUser returns the unused, unexpired invites addressed to
	// userID's phone, with WorkspaceName filled, newest first.
	ListPendingForUser(ctx context.Context, userID string) ([]Invite, error)
	// Accept atomically marks inviteID used and adds userID as a member, but
	// only while the invite is unused, unexpired, and addressed to userID's
	// phone; otherwise nothing changes and it returns ErrInviteInvalid (also
	// for an id that is not a UUID). It returns ErrAlreadyAMember if userID
	// already belongs to the workspace. Two concurrent accepts of one invite
	// therefore cannot both succeed. On success it returns the workspace id.
	Accept(ctx context.Context, inviteID, userID string) (string, error)
}
