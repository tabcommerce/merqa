package team

import (
	"context"
	"errors"
	"github.com/danielgtaylor/huma/v2"
	"github.com/google/uuid"
	"net/http"
	"slices"
	"tabcommerce.io/api/internal/http/identity"
	"tabcommerce.io/api/internal/modules/team"
	platformhttp "tabcommerce.io/platform/http"
)

type Handler struct{ service *team.Service }

func NewHandler(s *team.Service) *Handler { return &Handler{service: s} }
func (h *Handler) BeforeRegister(api huma.API) {
	api.UseMiddleware(func(ctx huma.Context, next func(huma.Context)) {
		permission, known := team.Required(ctx.Operation().OperationID, ctx.Param("kind"), ctx.Param("owner_type"))
		if known && permission == "" {
			next(ctx)
			return
		}
		ctx.SetHeader("Cache-Control", "private, no-store")
		access, err := identity.Access(ctx.Context())
		if err != nil {
			status := http.StatusUnauthorized
			if e, ok := err.(huma.StatusError); ok {
				status = e.GetStatus()
			}
			_ = huma.WriteErr(api, ctx, status, err.Error(), err)
			return
		}
		// The session middleware has already checked the narrower method,
		// template and parameter grant. Never grant broad employee capabilities
		// such as settings.manage or orders.write for an individual action.
		if access.Role == "support" && known {
			next(ctx)
			return
		}
		if access.Role != "owner" && permission == "external_apps.authorize" {
			platformhttp.WriteEnvelope(ctx, platformhttp.NewHumaError(403, "owner_required", "Only the store owner can authorize an app."))
			return
		}
		needsContent := ctx.Operation().OperationID == "savePolicy" && !slices.Contains(access.Permissions, "content.write")
		if access.Role != "owner" && (!known || needsContent || !slices.Contains(access.Permissions, permission)) {
			_ = huma.WriteErr(api, ctx, http.StatusForbidden, "This role cannot perform this action")
			return
		}
		next(ctx)
	})
}

func (h *Handler) Register(api huma.API) {
	op := func(id, method, path, summary string) huma.Operation {
		return huma.Operation{OperationID: id, Method: method, Path: "/api/v1/team" + path, Summary: summary, Tags: []string{"team"}, Errors: []int{400, 401, 402, 403, 409, 422, 503}}
	}
	huma.Register(api, op("getTeam", "GET", "", "List team members and pending invitations"), h.list)
	huma.Register(api, op("getTeamAccess", "GET", "/access", "Current store role and effective permissions"), h.access)
	huma.Register(api, op("createTeamInvitation", "POST", "/invitations", "Create a seven-day invitation link"), h.invite)
	huma.Register(api, op("acceptTeamInvitation", "POST", "/accept", "Accept an invitation for the signed-in email"), h.accept)
	huma.Register(api, op("revokeTeamInvitation", "DELETE", "/invitations/{invite_id}", "Revoke a pending invitation"), h.revoke)
	huma.Register(api, op("updateTeamMember", "PATCH", "/members/{user_id}", "Update employee permissions at the expected revision"), h.update)
	huma.Register(api, op("suspendTeamMember", "POST", "/members/{user_id}/suspend", "Suspend an owner or employee at the expected revision; they keep their role but lose store access"), h.suspend)
	huma.Register(api, op("reactivateTeamMember", "POST", "/members/{user_id}/reactivate", "Restore a suspended member's access at the expected revision"), h.reactivate)
	huma.Register(api, op("removeTeamMember", "DELETE", "/members/{user_id}", "Remove an owner or employee at the expected revision"), h.remove)
	huma.Register(api, op("listTeamRoles", "GET", "/roles", "List the selectable permissions and the store's built-in and custom roles"), h.roles)
	huma.Register(api, op("createTeamRole", "POST", "/roles", "Create a custom role from selectable permissions"), h.createRole)
	huma.Register(api, op("updateTeamRole", "PUT", "/roles/{role_id}", "Replace a custom role at the expected revision; its members get the new permissions on their next request"), h.updateRole)
	huma.Register(api, op("deleteTeamRole", "DELETE", "/roles/{role_id}", "Delete a custom role no member or pending invitation holds, at the expected revision"), h.deleteRole)
}
func mapError(err error) error {
	switch {
	case errors.Is(err, team.ErrForbidden):
		return platformhttp.NewHumaError(403, "team_forbidden", err.Error())
	case errors.Is(err, team.ErrInvitation):
		return platformhttp.NewHumaError(422, "invitation_unavailable", err.Error())
	case errors.Is(err, team.ErrConflict):
		return platformhttp.NewHumaError(409, "team_changed", err.Error())
	case errors.Is(err, team.ErrInvalidPermissions):
		return platformhttp.NewHumaError(422, "invalid_permissions", err.Error())
	case errors.Is(err, team.ErrSelf):
		return platformhttp.NewHumaError(422, "team_self", "You can't suspend or remove yourself.")
	case errors.Is(err, team.ErrSeatLimit):
		return platformhttp.NewHumaError(402, "seat_limit", err.Error())
	case errors.Is(err, team.ErrRole):
		return platformhttp.NewHumaError(422, "invalid_role", "Give the role a name of up to 60 characters that isn't Owner or a built-in role, and a description of up to 200 characters.")
	case errors.Is(err, team.ErrRoleNameTaken):
		return platformhttp.NewHumaError(409, "role_name_taken", "Another role already has this name.")
	case errors.Is(err, team.ErrRoleLimit):
		return platformhttp.NewHumaError(422, "role_limit", "A store can have up to 20 custom roles. Delete one first.")
	case errors.Is(err, team.ErrRoleInUse):
		return platformhttp.NewHumaError(409, "role_in_use", "This role is in use by members or pending invitations. Reassign or remove them first.")
	case errors.Is(err, team.ErrLastOwner):
		return platformhttp.NewHumaError(409, "last_owner", "A store needs at least one active owner.")
	}
	return err
}
func (h *Handler) list(ctx context.Context, _ *struct{}) (*rosterOutput, error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.List(ctx, a.StoreID, a.UserID)
	if err != nil {
		return nil, mapError(err)
	}
	return &rosterOutput{Body: platformhttp.Data(roster(out))}, nil
}
func (h *Handler) access(ctx context.Context, _ *struct{}) (*accessOutput, error) {
	a, err := identity.Access(ctx)
	if err != nil {
		return nil, err
	}
	permissions := a.Permissions
	if a.Role == "owner" {
		permissions = []string{"*"}
	}
	return &accessOutput{Body: platformhttp.Data(accessData{Role: a.Role, RoleName: a.RoleName, Permissions: permissions})}, nil
}
func (h *Handler) invite(ctx context.Context, in *inviteInput) (*inviteOutput, error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Invite(ctx, a.StoreID, a.UserID, in.Body.Email, in.Body.Assignment.module())
	if err != nil {
		return nil, mapError(err)
	}
	return &inviteOutput{Body: platformhttp.Data(Invitation{ID: out.ID, Token: out.Token, ExpiresAt: out.ExpiresAt})}, nil
}
func (h *Handler) accept(ctx context.Context, in *acceptInput) (*acceptOutput, error) {
	user, err := identity.User(ctx)
	if err != nil {
		return nil, err
	}
	store, err := h.service.Accept(ctx, user, in.Body.Token)
	if err != nil {
		return nil, mapError(err)
	}
	return &acceptOutput{CacheControl: "private, no-store", Body: platformhttp.Data(accepted{StoreID: store})}, nil
}
func (h *Handler) revoke(ctx context.Context, in *revokeInput) (*doneOutput, error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	if err = h.service.Revoke(ctx, a.StoreID, a.UserID, in.ID); err != nil {
		return nil, mapError(err)
	}
	return &doneOutput{Body: platformhttp.Data(done{OK: true})}, nil
}
func (h *Handler) update(ctx context.Context, in *memberInput) (*doneOutput, error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	if err = h.service.Update(ctx, a.StoreID, a.UserID, in.UserID, in.Body.Assignment.module(), in.Body.ExpectedRevision); err != nil {
		return nil, mapError(err)
	}
	return &doneOutput{Body: platformhttp.Data(done{OK: true})}, nil
}
func (h *Handler) remove(ctx context.Context, in *revisionInput) (*doneOutput, error) {
	return h.lifecycle(ctx, in, h.service.Remove)
}
func (h *Handler) suspend(ctx context.Context, in *revisionInput) (*doneOutput, error) {
	return h.lifecycle(ctx, in, h.service.Suspend)
}
func (h *Handler) reactivate(ctx context.Context, in *revisionInput) (*doneOutput, error) {
	return h.lifecycle(ctx, in, h.service.Reactivate)
}
func (h *Handler) lifecycle(ctx context.Context, in *revisionInput, change func(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, int64) error) (*doneOutput, error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	if err = change(ctx, a.StoreID, a.UserID, in.UserID, in.Body.ExpectedRevision); err != nil {
		return nil, mapError(err)
	}
	return &doneOutput{Body: platformhttp.Data(done{OK: true})}, nil
}

func (h *Handler) roles(ctx context.Context, _ *struct{}) (*roleListOutput, error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.Roles(ctx, a.StoreID, a.UserID)
	if err != nil {
		return nil, mapError(err)
	}
	return &roleListOutput{Body: platformhttp.Data(roleList(out))}, nil
}
func (h *Handler) createRole(ctx context.Context, in *roleCreateInput) (*roleOutput, error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.CreateRole(ctx, a.StoreID, a.UserID, in.Body.module())
	if err != nil {
		return nil, mapError(err)
	}
	return &roleOutput{Body: platformhttp.Data(role(out))}, nil
}
func (h *Handler) updateRole(ctx context.Context, in *roleUpdateInput) (*roleOutput, error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	out, err := h.service.UpdateRole(ctx, a.StoreID, a.UserID, in.ID, in.Body.RoleBody.module(), in.Body.ExpectedRevision)
	if err != nil {
		return nil, mapError(err)
	}
	return &roleOutput{Body: platformhttp.Data(role(out))}, nil
}
func (h *Handler) deleteRole(ctx context.Context, in *roleDeleteInput) (*doneOutput, error) {
	a, err := identity.Actor(ctx)
	if err != nil {
		return nil, err
	}
	if err = h.service.DeleteRole(ctx, a.StoreID, a.UserID, in.ID, in.Body.ExpectedRevision); err != nil {
		return nil, mapError(err)
	}
	return &doneOutput{Body: platformhttp.Data(done{OK: true})}, nil
}
