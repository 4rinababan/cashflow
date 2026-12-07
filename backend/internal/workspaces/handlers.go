package workspaces

import (
	"net/http"
	"time"

	"catetin-backend/internal/auth"
)

type workspaceResponse struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Role      string `json:"role,omitempty"`
	CreatedAt string `json:"createdAt"`
}

func toWorkspaceResponse(w Workspace, role Role) workspaceResponse {
	return workspaceResponse{
		ID:        w.ID,
		Name:      w.Name,
		Role:      string(role),
		CreatedAt: w.CreatedAt.UTC().Format(time.RFC3339),
	}
}

type memberResponse struct {
	UserID      string `json:"userId"`
	Phone       string `json:"phone"`
	Email       string `json:"email,omitempty"`
	DisplayName string `json:"displayName"`
	Role        string `json:"role"`
	CreatedAt   string `json:"createdAt"`
}

func toMemberResponse(m MemberWithUser) memberResponse {
	return memberResponse{
		UserID:      m.UserID,
		Phone:       m.Phone,
		Email:       m.Email,
		DisplayName: m.DisplayName,
		Role:        string(m.Role),
		CreatedAt:   m.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func requireUserID(w http.ResponseWriter, r *http.Request) (string, bool) {
	userID, ok := auth.UserIDFromContext(r.Context())
	if !ok {
		respondJSON(w, http.StatusUnauthorized, errorBody("not authenticated"))
		return "", false
	}
	return userID, true
}

type createWorkspaceRequest struct {
	Name string `json:"name"`
}

// CreateWorkspaceHandler handles POST /workspaces: the caller becomes Owner.
func CreateWorkspaceHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userID, ok := requireUserID(w, r)
		if !ok {
			return
		}
		var req createWorkspaceRequest
		if !decodeJSON(w, r, &req) {
			return
		}

		created, err := svc.CreateWorkspace(r.Context(), userID, req.Name)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		respondJSON(w, http.StatusCreated, toWorkspaceResponse(created, RoleOwner))
	}
}

// ListWorkspacesHandler handles GET /workspaces: every workspace the caller
// belongs to, with their role in each — what a workspace switcher needs.
func ListWorkspacesHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userID, ok := requireUserID(w, r)
		if !ok {
			return
		}

		list, err := svc.ListWorkspacesForUser(r.Context(), userID)
		if err != nil {
			writeServiceError(w, err)
			return
		}

		items := make([]workspaceResponse, 0, len(list))
		for _, wr := range list {
			items = append(items, toWorkspaceResponse(wr.Workspace, wr.Role))
		}
		respondJSON(w, http.StatusOK, items)
	}
}

type updateWorkspaceRequest struct {
	Name string `json:"name"`
}

// UpdateWorkspaceHandler handles PATCH /workspaces/{id}: rename. Owner-only.
func UpdateWorkspaceHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userID, ok := requireUserID(w, r)
		if !ok {
			return
		}
		var req updateWorkspaceRequest
		if !decodeJSON(w, r, &req) {
			return
		}

		updated, err := svc.RenameWorkspace(r.Context(), r.PathValue("id"), userID, req.Name)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		respondJSON(w, http.StatusOK, toWorkspaceResponse(updated, RoleOwner))
	}
}

// ListMembersHandler handles GET /workspaces/{id}/members. Any member.
func ListMembersHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userID, ok := requireUserID(w, r)
		if !ok {
			return
		}

		members, err := svc.ListMembers(r.Context(), r.PathValue("id"), userID)
		if err != nil {
			writeServiceError(w, err)
			return
		}

		items := make([]memberResponse, 0, len(members))
		for _, m := range members {
			items = append(items, toMemberResponse(m))
		}
		respondJSON(w, http.StatusOK, items)
	}
}

// RemoveMemberHandler handles DELETE /workspaces/{id}/members/{userId}. Owner-only.
func RemoveMemberHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userID, ok := requireUserID(w, r)
		if !ok {
			return
		}

		err := svc.RemoveMember(r.Context(), r.PathValue("id"), userID, r.PathValue("userId"))
		if err != nil {
			writeServiceError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

type inviteRequest struct {
	Phone string `json:"phone"`
}

type inviteResponse struct {
	ID            string `json:"id"`
	WorkspaceID   string `json:"workspaceId"`
	WorkspaceName string `json:"workspaceName,omitempty"`
	Phone         string `json:"phone"`
	ExpiresAt     string `json:"expiresAt"`
	CreatedAt     string `json:"createdAt"`
}

func toInviteResponse(i Invite) inviteResponse {
	return inviteResponse{
		ID:            i.ID,
		WorkspaceID:   i.WorkspaceID,
		WorkspaceName: i.WorkspaceName,
		Phone:         i.Phone,
		ExpiresAt:     i.ExpiresAt.UTC().Format(time.RFC3339),
		CreatedAt:     i.CreatedAt.UTC().Format(time.RFC3339),
	}
}

// InviteMemberHandler handles POST /workspaces/{id}/invites {phone}.
// Owner-only. The invitee sees it in the app under GET /workspaces/invites.
func InviteMemberHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userID, ok := requireUserID(w, r)
		if !ok {
			return
		}
		var req inviteRequest
		if !decodeJSON(w, r, &req) {
			return
		}
		if req.Phone == "" {
			respondJSON(w, http.StatusBadRequest, errorBody("phone is required"))
			return
		}

		inv, err := svc.InviteMember(r.Context(), r.PathValue("id"), userID, req.Phone)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		respondJSON(w, http.StatusCreated, toInviteResponse(inv))
	}
}

// ListMyInvitesHandler handles GET /workspaces/invites: the pending invites
// addressed to the caller's phone.
func ListMyInvitesHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userID, ok := requireUserID(w, r)
		if !ok {
			return
		}
		invites, err := svc.ListMyInvites(r.Context(), userID)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		out := make([]inviteResponse, 0, len(invites))
		for _, i := range invites {
			out = append(out, toInviteResponse(i))
		}
		respondJSON(w, http.StatusOK, map[string]any{"invites": out})
	}
}

// AcceptInviteHandler handles POST /workspaces/invites/{inviteId}/accept.
// Any authenticated user whose phone the invite is addressed to; joins them
// to the invite's workspace as a Member.
func AcceptInviteHandler(svc *Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userID, ok := requireUserID(w, r)
		if !ok {
			return
		}
		workspace, err := svc.AcceptInvite(r.Context(), r.PathValue("inviteId"), userID)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		respondJSON(w, http.StatusOK, toWorkspaceResponse(workspace, RoleMember))
	}
}
