package manager

import (
	"testing"

	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	"github.com/sdslabs/beastv4/pkg/auth"
)

func TestRedeployConfigCorrectnessHiddenManagers(t *testing.T) {
	db := setupRedeployConfigCorrectnessDB(t)
	c := redeployConfigCorrectnessFixture()
	author := database.User{Name: c.Author.Name, Email: c.Author.Email, Status: 2, AuthModel: auth.AuthModel{Username: "hidden-author", Role: core.USER_ROLES["author"]}}
	maintainer := database.User{Email: "hidden-manager@example.test", Status: 2, AuthModel: auth.AuthModel{Username: "hidden-manager", Role: core.USER_ROLES["maintainer"]}}
	for _, user := range []*database.User{&author, &maintainer} {
		if err := db.Create(user).Error; err != nil {
			t.Fatal(err)
		}
	}
	c.Maintainers = []config.Author{{Email: maintainer.Email}}
	var challenge database.Challenge
	if err := UpdateOrCreateChallengeDbEntry(&challenge, c, ""); err != nil {
		t.Fatalf("hidden managers could not create challenge: %v", err)
	}
	id := challenge.ID
	c.Challenge.Metadata.Description = "hidden-manager redeploy"
	if err := UpdateOrCreateChallengeDbEntry(&challenge, c, ""); err != nil {
		t.Fatalf("hidden managers could not refresh challenge: %v", err)
	}
	if challenge.ID != id || challenge.Description != c.Challenge.Metadata.Description {
		t.Fatalf("unexpected refreshed challenge: %+v", challenge)
	}
	for _, user := range []*database.User{&author, &maintainer} {
		if err := db.Model(user).Update("status", 1).Error; err != nil {
			t.Fatal(err)
		}
		c.Challenge.Metadata.Description = "must not persist"
		if err := UpdateOrCreateChallengeDbEntry(&challenge, c, ""); err == nil {
			t.Fatalf("banned manager %s accepted", user.Email)
		}
		var stored database.Challenge
		if err := db.First(&stored, id).Error; err != nil {
			t.Fatal(err)
		}
		if stored.Description != "hidden-manager redeploy" {
			t.Fatal("failed refresh changed stored description")
		}
		if err := db.Model(user).Update("status", 2).Error; err != nil {
			t.Fatal(err)
		}
	}
}
