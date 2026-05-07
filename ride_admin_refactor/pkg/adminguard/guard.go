package adminguard

import "strings"

type Guard struct{ SuperAdminPermission string }

func New() Guard { return Guard{SuperAdminPermission: "super_admin"} }
func (g Guard) NormalizePermission(permission string) string {
	return strings.TrimSpace(strings.ToLower(permission))
}
func (g Guard) IsSuperAdmin(permission string) bool {
	return g.NormalizePermission(permission) == g.SuperAdminPermission
}
