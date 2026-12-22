package database

import (
	"errors"
	"testing"

	"gorm.io/gorm"
)

func TestTagQueriesReturnChallengeRelations(t *testing.T) {
	cleanup := setupSubmissionTestDB(t)
	defer cleanup()

	challenge := createSubmissionTestChallenge(t, "tagged-challenge", -1, false)
	tags := []*Tag{{TagName: "web"}, {TagName: "linux"}}
	if err := UpdateTags(tags, &challenge); err != nil {
		t.Fatal(err)
	}

	related, err := GetRelatedTags(&challenge)
	if err != nil {
		t.Fatal(err)
	}
	if len(related) != 2 {
		t.Fatalf("expected two related tags, got %d", len(related))
	}

	unique, err := QueryAllUniqueTags()
	if err != nil {
		t.Fatal(err)
	}
	if len(unique) != 2 || unique[0] != "linux" || unique[1] != "web" {
		t.Fatalf("unexpected unique tags: %v", unique)
	}

	challenges, err := QueryRelatedChallenges(&Tag{TagName: "web"})
	if err != nil {
		t.Fatal(err)
	}
	if len(challenges) != 1 || challenges[0].ID != challenge.ID {
		t.Fatalf("unexpected related challenges: %#v", challenges)
	}
	if _, err := QueryRelatedChallenges(&Tag{TagName: "missing"}); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("expected missing tag error, got %v", err)
	}
}

func TestDeploymentPortConflictRollsBackRuntimeAndPorts(t *testing.T) {
	defer setupSubmissionTestDB(t)()
	first := createSubmissionTestChallenge(t, "first-port", -1, false)
	second := createSubmissionTestChallenge(t, "second-port", -1, false)
	first.ServerDeployed, second.ServerDeployed = "worker-a", "worker-b"
	if err := RecordDeployment(&first, "first", "docker", []uint32{8080}); err != nil {
		t.Fatal(err)
	}
	if err := RecordDeployment(&second, "second", "docker", []uint32{8080}); err != nil {
		t.Fatal(err)
	}
	second.ServerDeployed = "worker-a"
	if err := RecordDeployment(&second, "replacement", "docker", []uint32{8081, 8080}); err == nil {
		t.Fatal("accepted port owned by another challenge on the same worker")
	}
	got, err := QueryFirstChallengeEntry("name", second.Name)
	if err != nil || got.ContainerId != "second" || len(got.Ports) != 1 || got.Ports[0].Server != "worker-b" || got.Ports[0].PortNo != 8080 {
		t.Fatalf("deployment was partially replaced: %+v, %v", got, err)
	}
}

func TestChallengeIdentifiersAllowEmptyAndProtectActiveValues(t *testing.T) {
	cleanup := setupSubmissionTestDB(t)
	defer cleanup()

	first := Challenge{Name: "empty-identifiers-a", Format: "static", AuthorID: 1}
	second := Challenge{Name: "empty-identifiers-b", Format: "static", AuthorID: 1}
	if err := Db.Create(&first).Error; err != nil {
		t.Fatal(err)
	}
	if err := Db.Create(&second).Error; err != nil {
		t.Fatalf("empty identifiers should be reusable: %v", err)
	}

	first.ContainerId = "container-id"
	first.ImageId = "image-id"
	if err := Db.Save(&first).Error; err != nil {
		t.Fatal(err)
	}
	duplicate := Challenge{
		Name:        "duplicate-identifiers",
		Format:      "docker",
		AuthorID:    1,
		ContainerId: first.ContainerId,
		ImageId:     first.ImageId,
	}
	if err := Db.Create(&duplicate).Error; err == nil {
		t.Fatal("active challenge identifiers must remain unique")
	}

	if err := Db.Delete(&first).Error; err != nil {
		t.Fatal(err)
	}
	if err := Db.Create(&duplicate).Error; err != nil {
		t.Fatalf("deleted challenge identifiers should be reusable: %v", err)
	}
}

func TestSaveTransactionPreservesRepeatedActions(t *testing.T) {
	cleanup := setupSubmissionTestDB(t)
	defer cleanup()

	user := createSubmissionTestUser(t, "audit-user")
	challenge := createSubmissionTestChallenge(t, "audit-challenge", -1, false)
	for range 2 {
		if err := SaveTransaction(&Transaction{Action: "deploy", UserID: user.ID, ChallengeID: challenge.ID}); err != nil {
			t.Fatal(err)
		}
	}
	var count int64
	if err := Db.Model(&Transaction{}).Where("user_id = ? AND challenge_id = ? AND action = ?", user.ID, challenge.ID, "deploy").Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("transaction count = %d, want 2", count)
	}
}
