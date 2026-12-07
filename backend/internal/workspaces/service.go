package workspaces

import (
	"context"
	"strings"
	"time"

	"catetin-backend/internal/users"
)

// InviteTTL is how long an invite stays open.
const InviteTTL = 7 * 24 * time.Hour

// Service orchestrates workspaces, membership, and invites. It is the only
// thing HTTP handlers talk to.
type Service struct {
	workspaces WorkspaceStore
	members    MemberStore
	invites    InviteStore
	now        func() time.Time
}

func NewService(workspaces WorkspaceStore, members MemberStore, invites InviteStore) *Service {
	return &Service{workspaces: workspaces, members: members, invites: invites, now: time.Now}
}

// CreatePersonalWorkspace is called once, right after registration succeeds
// (see cmd/api/main.go's afterRegister hook) — every user gets exactly one
// of these automatically, so solo use requires no extra setup.
func (s *Service) CreatePersonalWorkspace(ctx context.Context, userID, displayName string) (Workspace, error) {
	return s.createWorkspaceWithOwner(ctx, userID, displayName+"'s Workspace")
}

// CreateWorkspace is user-initiated — e.g. a UMKM owner creating a shared
// workspace beyond their personal one.
func (s *Service) CreateWorkspace(ctx context.Context, ownerUserID, name string) (Workspace, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Workspace{}, ErrInvalidName
	}
	return s.createWorkspaceWithOwner(ctx, ownerUserID, name)
}

func (s *Service) createWorkspaceWithOwner(ctx context.Context, ownerUserID, name string) (Workspace, error) {
	created, err := s.workspaces.Create(ctx, Workspace{Name: name})
	if err != nil {
		return Workspace{}, err
	}
	if err := s.members.Add(ctx, Member{WorkspaceID: created.ID, UserID: ownerUserID, Role: RoleOwner}); err != nil {
		return Workspace{}, err
	}
	return created, nil
}

// ListWorkspacesForUser returns every workspace userID belongs to, with
// their role in each — what a workspace switcher needs.
func (s *Service) ListWorkspacesForUser(ctx context.Context, userID string) ([]WorkspaceWithRole, error) {
	return s.members.ListForUser(ctx, userID)
}

// RequireMembership returns the caller's membership row, or ErrNotFound if
// they are not a member (never distinguishing "doesn't exist" from "you're
// not in it") — every ledger/report/receipt request calls this first (see
// internal/server middleware wiring).
func (s *Service) RequireMembership(ctx context.Context, workspaceID, userID string) (Member, error) {
	return s.members.Get(ctx, workspaceID, userID)
}

func (s *Service) ListMembers(ctx context.Context, workspaceID, callerUserID string) ([]MemberWithUser, error) {
	if _, err := s.RequireMembership(ctx, workspaceID, callerUserID); err != nil {
		return nil, err
	}
	return s.members.ListForWorkspace(ctx, workspaceID)
}

func (s *Service) RenameWorkspace(ctx context.Context, workspaceID, callerUserID, name string) (Workspace, error) {
	if err := s.requireOwner(ctx, workspaceID, callerUserID); err != nil {
		return Workspace{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return Workspace{}, ErrInvalidName
	}
	return s.workspaces.UpdateName(ctx, workspaceID, name)
}

// RemoveMember lets an owner remove a member (never the owner themselves —
// v1 has no ownership transfer and no "leave" flow, see docs/roadmap.md).
func (s *Service) RemoveMember(ctx context.Context, workspaceID, callerUserID, targetUserID string) error {
	if err := s.requireOwner(ctx, workspaceID, callerUserID); err != nil {
		return err
	}
	target, err := s.members.Get(ctx, workspaceID, targetUserID)
	if err != nil {
		return err
	}
	if target.Role == RoleOwner {
		return ErrCannotRemoveOwner
	}
	return s.members.Remove(ctx, workspaceID, targetUserID)
}

// InviteMember invites rawPhone to the workspace. Owner-only. The number
// does not need an account yet: the invite waits for whoever signs up with
// it, until InviteTTL.
func (s *Service) InviteMember(ctx context.Context, workspaceID, callerUserID, rawPhone string) (Invite, error) {
	if err := s.requireOwner(ctx, workspaceID, callerUserID); err != nil {
		return Invite{}, err
	}
	phone, err := users.NormalizePhone(rawPhone)
	if err != nil {
		return Invite{}, ErrInvalidPhone
	}
	return s.invites.Create(ctx, Invite{
		WorkspaceID: workspaceID,
		Phone:       phone,
		InvitedBy:   callerUserID,
		ExpiresAt:   s.now().Add(InviteTTL),
	})
}

// ListMyInvites returns the pending invites addressed to userID's phone.
func (s *Service) ListMyInvites(ctx context.Context, userID string) ([]Invite, error) {
	return s.invites.ListPendingForUser(ctx, userID)
}

// AcceptInvite adds acceptingUserID to the invite's workspace as a member.
// The invite must be unexpired, not already used, and addressed to the
// accepting user's phone; accepting it twice, from another account, or with
// an unknown id returns the same ErrInviteInvalid in every case.
func (s *Service) AcceptInvite(ctx context.Context, inviteID, acceptingUserID string) (Workspace, error) {
	workspaceID, err := s.invites.Accept(ctx, inviteID, acceptingUserID)
	if err != nil {
		return Workspace{}, err
	}
	return s.workspaces.GetByID(ctx, workspaceID)
}

// RemoveUserFromAllWorkspaces is called once, just before userID's account is
// permanently deleted (see internal/auth.Service.DeleteAccount, wired from
// cmd/api/main.go). For every workspace they belong to: if they were its
// only member, the whole workspace — and, via ON DELETE CASCADE on
// workspace_id (migrations/0005), every account/category/transaction in it —
// is deleted along with them, since nobody else could ever reach it anyway.
// If other members remain, this leaves the workspace and its data alone;
// the user's own membership row disappears on its own once the user row
// itself is deleted (ON DELETE CASCADE on workspace_members.user_id).
func (s *Service) RemoveUserFromAllWorkspaces(ctx context.Context, userID string) error {
	memberships, err := s.members.ListForUser(ctx, userID)
	if err != nil {
		return err
	}
	for _, ws := range memberships {
		members, err := s.members.ListForWorkspace(ctx, ws.ID)
		if err != nil {
			return err
		}
		if len(members) <= 1 {
			if err := s.workspaces.Delete(ctx, ws.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) requireOwner(ctx context.Context, workspaceID, userID string) error {
	member, err := s.RequireMembership(ctx, workspaceID, userID)
	if err != nil {
		return err
	}
	if member.Role != RoleOwner {
		return ErrForbidden
	}
	return nil
}
