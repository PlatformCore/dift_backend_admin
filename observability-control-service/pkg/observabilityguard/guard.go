package observabilityguard

import "strings"

func NormalizeID(id string) string { return strings.TrimSpace(id) }
func Required(v string) bool       { return strings.TrimSpace(v) != "" }
