package team

import (
	"time"

	"github.com/google/uuid"
	"tabcommerce.io/api/internal/modules/team"
	platformhttp "tabcommerce.io/platform/http"
)

// Assignment is a built-in employee role with its optional extra grants, or
// role "custom" with the ID of one of the store's roles.
type Assignment struct {
	Role   string     `json:"role" enum:"staff,marketer,designer,developer,custom"`
	RoleID *uuid.UUID `json:"role_id,omitempty" format:"uuid" doc:"The store's custom role; required exactly when role is custom"`
	Grants []string   `json:"grants" maxItems:"2" doc:"Extra permissions of a built-in role (orders.refund, products.delete); empty for a custom role, whose selection already says"`
}

func (a Assignment) module() team.Assignment {
	return team.Assignment{Role: a.Role, RoleID: a.RoleID, Grants: a.Grants}
}

// Member is one owner or employee. Owners carry a revision too, for
// suspend/reactivate/remove.
type Member struct {
	UserID   uuid.UUID  `json:"user_id"`
	Name     string     `json:"name"`
	Email    string     `json:"email"`
	Role     string     `json:"role" doc:"owner, a built-in employee role, or custom"`
	RoleID   *uuid.UUID `json:"role_id" nullable:"true" format:"uuid" doc:"The member's custom role; null for owners and built-in roles"`
	RoleName string     `json:"role_name" doc:"Name of the custom role; empty for owners and built-in roles"`
	Grants   []string   `json:"grants"`
	Revision int64      `json:"revision"`
	Status   string     `json:"status" enum:"active,suspended"`
}

type PendingInvitation struct {
	ID        uuid.UUID  `json:"id"`
	Email     string     `json:"email"`
	Role      string     `json:"role" enum:"staff,marketer,designer,developer,custom"`
	RoleID    *uuid.UUID `json:"role_id" nullable:"true" format:"uuid" doc:"The invitation's custom role; null for built-in roles"`
	RoleName  string     `json:"role_name" doc:"Name of the custom role; empty for built-in roles"`
	Grants    []string   `json:"grants"`
	ExpiresAt time.Time  `json:"expires_at"`
}

type Roster struct {
	Members     []Member            `json:"members"`
	Invitations []PendingInvitation `json:"invitations"`
}

func roster(r team.Roster) Roster {
	out := Roster{Members: make([]Member, 0, len(r.Members)), Invitations: make([]PendingInvitation, 0, len(r.Invitations))}
	for _, m := range r.Members {
		out.Members = append(out.Members, Member{UserID: m.UserID, Name: m.Name, Email: m.Email, Role: m.Role, RoleID: m.RoleID, RoleName: m.RoleName, Grants: m.Grants, Revision: m.Revision, Status: m.Status})
	}
	for _, i := range r.Invitations {
		out.Invitations = append(out.Invitations, PendingInvitation{ID: i.ID, Email: i.Email, Role: i.Role, RoleID: i.RoleID, RoleName: i.RoleName, Grants: i.Grants, ExpiresAt: i.ExpiresAt})
	}
	return out
}

type Invitation struct {
	ID        uuid.UUID `json:"id"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

type rosterOutput struct {
	Body platformhttp.Envelope[Roster]
}
type accessData struct {
	Role        string   `json:"role" doc:"owner, a built-in employee role, or custom"`
	RoleName    string   `json:"role_name" doc:"Name of the custom role; empty for owners and built-in roles"`
	Permissions []string `json:"permissions"`
}
type accessOutput struct {
	Body platformhttp.Envelope[accessData]
}
type inviteInput struct {
	Body struct {
		Email string `json:"email" format:"email" maxLength:"254"`
		Assignment
	}
}
type inviteOutput struct {
	Body platformhttp.Envelope[Invitation]
}
type acceptInput struct {
	Body struct {
		Token string `json:"token" minLength:"43" maxLength:"43"`
	}
}
type acceptOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         platformhttp.Envelope[accepted]
}
type accepted struct {
	StoreID uuid.UUID `json:"store_id"`
}
type revokeInput struct {
	ID uuid.UUID `path:"invite_id"`
}
type memberInput struct {
	UserID uuid.UUID `path:"user_id"`
	Body   struct {
		Assignment
		ExpectedRevision int64 `json:"expected_revision" minimum:"1"`
	}
}

// revisionInput targets a member at the revision the client last read.
type revisionInput struct {
	UserID uuid.UUID `path:"user_id"`
	Body   struct {
		ExpectedRevision int64 `json:"expected_revision" minimum:"1"`
	}
}
type doneOutput struct{ Body platformhttp.Envelope[done] }
type done struct {
	OK bool `json:"ok"`
}

// SelectablePermission is one permission a custom role may add to what every
// employee has (packages/contracts/team.md "Custom roles").
type SelectablePermission struct {
	Key      string   `json:"key"`
	Requires []string `json:"requires" doc:"Selectable permissions that must be selected with this one"`
}

// Role is a built-in or custom role as a selection of the catalogue.
type Role struct {
	ID          *uuid.UUID `json:"id" nullable:"true" format:"uuid" doc:"Custom role ID; null for a built-in role"`
	Key         string     `json:"key" enum:"staff,marketer,designer,developer,custom" doc:"The built-in role, or custom"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Builtin     bool       `json:"builtin"`
	Permissions []string   `json:"permissions" doc:"Selected catalogue permissions, sorted"`
	Revision    int64      `json:"revision" doc:"Expected revision for update and delete; 0 for a built-in role"`
	Members     int64      `json:"members" doc:"Members holding the role, suspended ones included"`
	Invitations int64      `json:"invitations" doc:"Pending invitations carrying the role"`
}

type RoleList struct {
	Permissions []SelectablePermission `json:"permissions"`
	Roles       []Role                 `json:"roles"`
}

func role(r team.Role) Role {
	out := Role{Key: r.Key, Name: r.Name, Description: r.Description, Builtin: r.Builtin, Permissions: r.Permissions, Revision: r.Revision, Members: r.Members, Invitations: r.Invitations}
	if !r.Builtin {
		out.ID = &r.ID
	}
	return out
}

func roleList(l team.RoleList) RoleList {
	out := RoleList{Permissions: make([]SelectablePermission, 0, len(l.Permissions)), Roles: make([]Role, 0, len(l.Roles))}
	for _, p := range l.Permissions {
		requires := p.Requires
		if requires == nil {
			requires = []string{}
		}
		out.Permissions = append(out.Permissions, SelectablePermission{Key: p.Key, Requires: requires})
	}
	for _, r := range l.Roles {
		out.Roles = append(out.Roles, role(r))
	}
	return out
}

// RoleBody is what an owner chooses for a custom role. The name is trimmed
// and checked against reserved and existing names by the module.
type RoleBody struct {
	Name        string   `json:"name" minLength:"1" maxLength:"60"`
	Description string   `json:"description,omitempty" maxLength:"200"`
	Permissions []string `json:"permissions" maxItems:"32" doc:"Catalogue keys from GET /team/roles; each key's requirements must be selected too"`
}

func (b RoleBody) module() team.RoleInput {
	return team.RoleInput{Name: b.Name, Description: b.Description, Permissions: b.Permissions}
}

type roleListOutput struct {
	Body platformhttp.Envelope[RoleList]
}
type roleOutput struct {
	Body platformhttp.Envelope[Role]
}
type roleCreateInput struct {
	Body RoleBody
}
type roleUpdateInput struct {
	ID   uuid.UUID `path:"role_id"`
	Body struct {
		RoleBody
		ExpectedRevision int64 `json:"expected_revision" minimum:"1"`
	}
}
type roleDeleteInput struct {
	ID   uuid.UUID `path:"role_id"`
	Body struct {
		ExpectedRevision int64 `json:"expected_revision" minimum:"1"`
	}
}
