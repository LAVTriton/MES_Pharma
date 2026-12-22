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
	PermAuditRead          Permission = "audit:read"
	PermAuditVerify        Permission = "audit:verify"
	PermESignSign          Permission = "esign:sign"
	PermESignCosign        Permission = "esign:cosign"
	PermESignRead          Permission = "esign:read"
	PermEquipmentRead      Permission = "equipment:read"
	PermEquipmentManage    Permission = "equipment:manage"
	PermEquipmentClearance Permission = "equipment:clearance"
	PermEquipmentCalibrate Permission = "equipment:calibrate"
	PermRecipeRead         Permission = "recipe:read"
	PermRecipeManage       Permission = "recipe:manage"
	PermRecipeApprove      Permission = "recipe:approve"
	PermInventoryRead      Permission = "inventory:read"
	PermInventoryOperate   Permission = "inventory:operate"
	PermInventoryQuality   Permission = "inventory:quality"
	PermWeighDispense      Permission = "weighdispense:execute"
	PermBatchRead          Permission = "batch:read"
	PermBatchExecute       Permission = "batch:execute"
	PermBatchRelease       Permission = "batch:release"
	PermDeviationRead      Permission = "deviation:read"
	PermDeviationResolve   Permission = "deviation:resolve"
	PermIntegrationsRead   Permission = "integrations:read"
	PermIntegrationsSync   Permission = "integrations:sync"
	PermReportsRead        Permission = "reports:read"
	PermReportsExport      Permission = "reports:export"
	PermSystemAdmin        Permission = "system:admin"
)

// rolePermissions фиксирует матрицу разделения обязанностей (Segregation of Duties, GMP Annex 11).
// Администратор системы не имеет прав производственного исполнения, дозирования,
// закрытия отклонений, синхронизации внешних систем и выпуска серий QA.
var rolePermissions = map[Role][]Permission{
	RoleOperator: {
		PermBatchRead,
		PermBatchExecute,
		PermWeighDispense,
		PermDeviationRead,
		PermESignSign,
		PermESignRead,
		PermAuditRead,
		PermEquipmentRead,
		PermEquipmentClearance,
		PermRecipeRead,
		PermInventoryRead,
		PermInventoryOperate,
		PermIntegrationsRead,
		PermReportsRead,
	},
	RoleSupervisor: {
		PermBatchRead,
		PermBatchExecute,
		PermWeighDispense,
		PermDeviationRead,
		PermESignSign,
		PermESignCosign,
		PermESignRead,
		PermAuditRead,
		PermAuditVerify,
		PermEquipmentRead,
		PermEquipmentManage,
		PermEquipmentClearance,
		PermRecipeRead,
		PermRecipeManage,
		PermInventoryRead,
		PermInventoryOperate,
		PermIntegrationsRead,
		PermIntegrationsSync,
		PermReportsRead,
		PermReportsExport,
	},
	RoleQA: {
		PermBatchRead,
		PermBatchRelease,
		PermDeviationRead,
		PermDeviationResolve,
		PermRecipeRead,
		PermRecipeManage,
		PermRecipeApprove,
		PermESignSign,
		PermESignCosign,
		PermESignRead,
		PermAuditRead,
		PermAuditVerify,
		PermEquipmentRead,
		PermEquipmentManage,
		PermEquipmentClearance,
		PermEquipmentCalibrate,
		PermInventoryRead,
		PermInventoryOperate,
		PermInventoryQuality,
		PermIntegrationsRead,
		PermIntegrationsSync,
		PermReportsRead,
		PermReportsExport,
	},
	RoleMetrologist: {
		PermBatchRead,
		PermEquipmentRead,
		PermEquipmentManage,
		PermEquipmentCalibrate,
		PermRecipeRead,
		PermESignSign,
		PermESignRead,
		PermAuditRead,
		PermReportsRead,
	},
	RoleAuditor: {
		PermBatchRead,
		PermDeviationRead,
		PermAuditRead,
		PermAuditVerify,
		PermESignRead,
		PermEquipmentRead,
		PermRecipeRead,
		PermInventoryRead,
		PermIntegrationsRead,
		PermReportsRead,
		PermReportsExport,
	},
	RoleAdmin: {
		PermSystemAdmin,
		PermEquipmentRead,
		PermEquipmentManage,
		PermAuditRead,
		PermAuditVerify,
		PermESignRead,
		PermIntegrationsRead,
		PermReportsRead,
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
	out := make([]Permission, 0, 16)
	for _, r := range roles {
		for _, p := range rolePermissions[r] {
			if _, ok := seen[p]; !ok {
				seen[p] = struct{}{}
				out = append(out, p)
			}
		}
	}
	slices.Sort(out)
	return out
}
