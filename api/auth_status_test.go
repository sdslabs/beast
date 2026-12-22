package api

import (
	"testing"

	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/core/database"
	"github.com/sdslabs/beastv4/pkg/auth"
	"gorm.io/gorm"
)

func TestExecStatusPreservesRoleAndOwnership(t *testing.T) {
	challenge := database.Challenge{AuthorID: 1}
	for _, status := range []uint{0, 1, 2, 3} {
		for _, role := range []string{"admin", "author", "maintainer", "contestant"} {
			for _, owner := range []bool{false, true} {
				for _, maintainer := range []bool{false, true} {
					id := uint(2)
					if owner {
						id = challenge.AuthorID
					}
					user := database.User{Model: gorm.Model{ID: id}, Status: status, AuthModel: auth.AuthModel{Role: core.USER_ROLES[role]}}
					want := (status == 0 || status == 2) && (role == "admin" || (role == "author" || role == "maintainer") && (owner || maintainer))
					if got := userCanExecChallenge(user, challenge, maintainer); got != want {
						t.Errorf("status=%d role=%s owner=%v maintainer=%v: got %v, want %v", status, role, owner, maintainer, got, want)
					}
				}
			}
		}
	}
}
