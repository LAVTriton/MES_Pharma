package auth

import "slices"

// Role — роль пользователя в матрице GMP RBAC.
type Role string

const (
	RoleOperator    Role = "operator"
	RoleSupervisor  Role = "supervisor"
	RoleQA          Role = "qa"
	RoleMetrologist Role = "metrologist"
	RoleAdmin       Role = "admin"
	RoleAuditor     Role = "auditor"
)

// Permission — атомарное разрешение на выполнение прикладной или служебной операции.
type Permission string

const (
	PermAuditRead       Permission = "audit:read"
	PermAuditVerify     Permission = "audit:verify"
	PermESignSign       Permission = "esign:sign"
	PermESignCosign     Permission = "esign:cosign"
	PermESignRead       Permission = "esign:read"
	PermEquipmentManage Permission = "equipment:manage"
	PermRecipeApprove   Permission = "recipe:approve"
	PermBatchExecute    Permission = "batch:execute"
	PermSystemAdmin     Permission = "system:admin"
)

// rolePermissions фиксирует матрицу разделения обязанностей (Segregation of Duties, GMP Annex 11).
// Администратор системы не имеет прав производственного исполнения и выпуска серий QA.
var rolePermissions = map[Role][]Permission{
	RoleOperator: {
		PermBatchExecute,
		PermESignSign,
		PermESignRead,
		PermAuditRead,
	},
	RoleSupervisor: {
		PermBatchExecute,
		PermESignSign,
		PermESignCosign,
		PermESignRead,
		PermAuditRead,
		PermAuditVerify,
	},
	RoleQA: {
		PermRecipeApprove,
		PermESignSign,
		PermESignCosign,
		PermESignRead,
		PermAuditRead,
		PermAuditVerify,
	},
	RoleMetrologist: {
		PermEquipmentManage,
		PermESignSign,
		PermESignRead,
		PermAuditRead,
	},
	RoleAuditor: {
		PermAuditRead,
		PermAuditVerify,
		PermESignRead,
	},
	RoleAdmin: {
		PermSystemAdmin,
		PermEquipmentManage,
		PermAuditRead,
		PermAuditVerify,
		PermESignRead,
	},
}

// HasPermission проверяет наличие разрешения хотя бы у одной из ролей субъекта.
func HasPermission(roles []Role, perm Permission) bool {
	for _, r := range roles {
		if perms, ok := rolePermissions[r]; ok && slices.Contains(perms, perm) {
			return true
		}
	}
	return false
}

// HasAnyRole проверяет наличие хотя бы одной из указанных ролей.
func HasAnyRole(roles []Role, allowed ...Role) bool {
	for _, r := range roles {
		if slices.Contains(allowed, r) {
			return true
		}
	}
	return false
}

// PermissionsForRoles возвращает дедуплицированный отсортированный список разрешений для набора ролей.
func PermissionsForRoles(roles []Role) []Permission {
	seen := make(map[Permission]struct{})
	out := make([]Permission, 0, 8)
	for _, r := range roles {
		for _, p := range rolePermissions[r] {
			if _, exists := seen[p]; !exists {
				seen[p] = struct{}{}
				out = append(out, p)
			}
		}
	}
	slices.Sort(out)
	return out
}
