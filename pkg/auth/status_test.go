package auth

import "testing"

func TestUserStatusAllowsAccess(t *testing.T) {
	for _, status := range []uint{0, 1, 2, 3, ^uint(0)} {
		if got, want := UserStatusAllowsAccess(status), status == 0 || status == 2; got != want {
			t.Errorf("status %d: got %v, want %v", status, got, want)
		}
	}
}
