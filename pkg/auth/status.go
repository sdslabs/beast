package auth

// UserStatusAllowsAccess includes hidden users (2), but excludes banned users (1)
// and unknown statuses. Visibility does not change authentication or role access.
func UserStatusAllowsAccess(status uint) bool {
	return status == 0 || status == 2
}
