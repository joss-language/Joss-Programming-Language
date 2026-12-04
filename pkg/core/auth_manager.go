package core

// EnsureAuthTables creates and patches the complete framework authentication
// schema through the canonical DB-agnostic implementation.
func (r *Runtime) EnsureAuthTables() {
	if r.GetDB() == nil {
		return
	}

	prefix := "js_"
	if val, ok := r.Env["PREFIX"]; ok {
		prefix = val
	}
	rolesTable := prefix + "roles"
	usersTable := prefix + "users"
	r.ensureAuthTables(usersTable, rolesTable, prefix)
}
