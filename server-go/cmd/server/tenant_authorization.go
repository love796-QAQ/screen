package main

// tenantScope is deliberately attached to the role permission, rather than
// combined independently with a member's other roles. This prevents a role
// that grants an action from being widened by a different role's scope.
type tenantScope string

const (
	tenantScopeSelfDepartment tenantScope = "self_department"
	tenantScopeSubtree        tenantScope = "subtree"
	tenantScopeOrganization   tenantScope = "organization"
)

type tenantRolePermission struct {
	Action string
	Scope  tenantScope
}

type tenantRoleAssignment struct {
	RoleID      string
	Permissions []tenantRolePermission
}

type tenantTargetRelation struct {
	SameDepartment bool
	InSubtree      bool
	InOrganization bool
}

func (r tenantTargetRelation) permits(scope tenantScope) bool {
	switch scope {
	case tenantScopeSelfDepartment:
		return r.SameDepartment
	case tenantScopeSubtree:
		return r.InSubtree
	case tenantScopeOrganization:
		return r.InOrganization
	default:
		return false
	}
}

// tenantRolesAllow returns true only where one permission tuple grants both
// the requested action and a scope containing the target.
func tenantRolesAllow(roles []tenantRoleAssignment, action string, target tenantTargetRelation) bool {
	for _, role := range roles {
		for _, permission := range role.Permissions {
			if permission.Action == action && target.permits(permission.Scope) {
				return true
			}
		}
	}
	return false
}
