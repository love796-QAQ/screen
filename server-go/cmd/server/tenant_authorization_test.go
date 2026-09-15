package main

import "testing"

func TestTenantRolesKeepActionAndScopePaired(t *testing.T) {
	roles := []tenantRoleAssignment{
		{RoleID: "self-operator", Permissions: []tenantRolePermission{{Action: "device.read", Scope: tenantScopeSelfDepartment}}},
		{RoleID: "org-auditor", Permissions: []tenantRolePermission{{Action: "audit.read", Scope: tenantScopeOrganization}}},
	}
	otherDepartment := tenantTargetRelation{InSubtree: true, InOrganization: true}
	if tenantRolesAllow(roles, "device.read", otherDepartment) {
		t.Fatal("device.read was widened by another role's organization scope")
	}
	if !tenantRolesAllow(roles, "audit.read", otherDepartment) {
		t.Fatal("organization audit permission was not honored")
	}
	if !tenantRolesAllow(roles, "device.read", tenantTargetRelation{SameDepartment: true, InSubtree: true, InOrganization: true}) {
		t.Fatal("same-department permission was not honored")
	}
}

func TestTenantRoleUnknownScopeFailsClosed(t *testing.T) {
	roles := []tenantRoleAssignment{{Permissions: []tenantRolePermission{{Action: "gateway.operate", Scope: tenantScope("unknown")}}}}
	if tenantRolesAllow(roles, "gateway.operate", tenantTargetRelation{SameDepartment: true, InSubtree: true, InOrganization: true}) {
		t.Fatal("unknown scope was allowed")
	}
}
