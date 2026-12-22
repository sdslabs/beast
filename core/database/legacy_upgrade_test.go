package database

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sdslabs/beastv4/core"
)

func TestLegacyDatabaseUpgrade(t *testing.T) {
	t.Cleanup(setupIsolatedTestDB(t))
	fixture, err := os.ReadFile("testdata/legacy_upgrade.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := Db.Exec(string(fixture)).Error; err != nil {
		t.Fatal(err)
	}
	// Avoid generating a new bootstrap account; the existing account and its
	// score must survive startup unchanged.
	if err := Db.Exec("UPDATE users SET email = ? WHERE id = 1", core.DEFAULT_USER_EMAIL).Error; err != nil {
		t.Fatal(err)
	}
	for run := 0; run < 2; run++ {
		if err := Init(); err != nil {
			t.Fatalf("startup %d: %v", run, err)
		}
		var submissions []UserChallenges
		if err := Db.Order("challenge_id").Find(&submissions).Error; err != nil {
			t.Fatal(err)
		}
		if len(submissions) != 3 {
			t.Fatalf("submissions: %+v", submissions)
		}
		winner := submissions[0]
		if winner.ID != 2 || winner.Tries != 9 || !winner.Solved || !winner.Cheating || winner.Flag != "winning-flag" || !winner.CreatedAt.Equal(time.Date(2020, 1, 3, 0, 0, 0, 0, time.UTC)) {
			t.Fatalf("winning solve changed: %+v", winner)
		}
		if got := submissions[1]; got.ID != 4 || got.Tries != 11 || got.Solved || !got.Cheating || got.Flag != "first-attempt" {
			t.Fatalf("unsolved attempts changed: %+v", got)
		}
		if got := submissions[2]; got.ID != 6 || got.Tries != 7 || !got.Solved || got.Flag != "single-solve" {
			t.Fatalf("single solve changed: %+v", got)
		}
		var user User
		if err := Db.First(&user, 1).Error; err != nil || user.Score != 900 {
			t.Fatalf("score changed: %d, %v", user.Score, err)
		}
		var notifications []Notification
		if err := Db.Unscoped().Order("id").Find(&notifications).Error; err != nil {
			t.Fatal(err)
		}
		if len(notifications) != 3 || notifications[0].Description != "first" || notifications[1].Description != "second" || notifications[2].Description != "history" || !notifications[2].DeletedAt.Valid {
			t.Fatalf("notification history changed: %+v", notifications)
		}
		var challenges []Challenge
		if err := Db.Unscoped().Order("id").Find(&challenges).Error; err != nil {
			t.Fatal(err)
		}
		if len(challenges) != 4 || challenges[0].ImageId != "" || challenges[1].ImageId != "" || challenges[2].ImageId != "real-image" || challenges[3].ImageId != "IMAGEXNAXnot-a-placeholder" || challenges[1].ContainerId != "old-container" {
			t.Fatalf("runtime identifiers changed: %+v", challenges)
		}
		var ports []Port
		if err := Db.Order("id").Find(&ports).Error; err != nil {
			t.Fatal(err)
		}
		if len(ports) != 2 || ports[0].Server != "worker-a" || ports[1].Server != "worker-b" {
			t.Fatalf("port ownership changed: %+v", ports)
		}
	}

	// Verify the upgraded constraints, including removal of legacy global
	// uniqueness, without retaining the probe records.
	tx := Db.Begin()
	defer tx.Rollback()
	for _, statement := range []string{
		`INSERT INTO ports (challenge_id, server, port_no) VALUES (2, 'worker-b', 8080)`,
		`INSERT INTO notifications (title, description) VALUES ('Notice', 'new announcement')`,
		`UPDATE challenges SET container_id = '' WHERE id = 2`,
	} {
		if err := tx.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Rollback().Error; err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO ports (challenge_id, server, port_no) VALUES (2, 'worker-a', 8080)`,
		`INSERT INTO user_challenges (user_id, challenge_id) VALUES (1, 1)`,
		`UPDATE challenges SET image_id = 'real-image' WHERE id = 1`,
		`UPDATE challenges SET container_id = 'real-container' WHERE id = 1`,
	} {
		tx := Db.Begin()
		err := tx.Exec(statement).Error
		tx.Rollback()
		if err == nil {
			t.Fatalf("missing uniqueness guard: %s", statement)
		}
	}
}

func TestLegacyPartialDatabaseUpgrade(t *testing.T) {
	for _, tc := range []struct {
		name       string
		alter      string
		rows       int64
		firstTries uint
		firstFlag  string
	}{
		{"missing solved", `ALTER TABLE user_challenges DROP COLUMN solved`, 3, 9, "wrong"},
		{"missing tries", `ALTER TABLE user_challenges DROP COLUMN tries`, 3, 0, "winning-flag"},
		{"missing created_at", `ALTER TABLE user_challenges DROP COLUMN created_at`, 3, 9, "winning-flag"},
		{"missing id", `ALTER TABLE user_challenges DROP COLUMN id`, 3, 9, "winning-flag"},
		{"missing submission metadata", `ALTER TABLE user_challenges DROP COLUMN solved, DROP COLUMN tries, DROP COLUMN created_at, DROP COLUMN cheating, DROP COLUMN flag`, 3, 0, ""},
		{"missing user key", `ALTER TABLE user_challenges DROP COLUMN user_id`, 6, 2, "wrong"},
		{"missing challenge key", `ALTER TABLE user_challenges DROP COLUMN challenge_id`, 6, 2, "wrong"},
		{"missing runtime metadata", `ALTER TABLE challenges DROP COLUMN image_id, DROP COLUMN server_deployed`, 3, 9, "winning-flag"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(setupIsolatedTestDB(t))
			fixture, err := os.ReadFile("testdata/legacy_upgrade.sql")
			if err != nil {
				t.Fatal(err)
			}
			if err := Db.Exec(string(fixture)).Error; err != nil {
				t.Fatal(err)
			}
			if err := Db.Exec(tc.alter).Error; err != nil {
				t.Fatal(err)
			}
			if err := Db.Exec("UPDATE users SET email = ? WHERE id = 1", core.DEFAULT_USER_EMAIL).Error; err != nil {
				t.Fatal(err)
			}
			for run := 0; run < 2; run++ {
				if err := Init(); err != nil {
					t.Fatalf("startup %d: %v", run, err)
				}
				var rows []UserChallenges
				if err := Db.Order("id").Find(&rows).Error; err != nil {
					t.Fatal(err)
				}
				if int64(len(rows)) != tc.rows || rows[0].Tries != tc.firstTries || rows[0].Flag != tc.firstFlag {
					t.Fatalf("startup %d: submission history changed: %+v", run, rows)
				}
				var count int64
				if err := Db.Unscoped().Model(&Notification{}).Count(&count).Error; err != nil || count != 3 {
					t.Fatalf("notification history: %d, %v", count, err)
				}
				if err := Db.Model(&Port{}).Count(&count).Error; err != nil || count != 2 {
					t.Fatalf("port history: %d, %v", count, err)
				}
				if tc.name == "missing runtime metadata" {
					var ports []Port
					if err := Db.Find(&ports).Error; err != nil {
						t.Fatal(err)
					}
					for _, port := range ports {
						if port.Server != "" {
							t.Fatalf("invented port worker: %+v", port)
						}
					}
				}
				var user User
				if err := Db.First(&user, 1).Error; err != nil || user.Score != 900 {
					t.Fatalf("score changed: %d, %v", user.Score, err)
				}
			}
		})
	}
}

func TestLegacyEmptyPartialTablesUpgrade(t *testing.T) {
	t.Cleanup(setupIsolatedTestDB(t))
	fixture, err := os.ReadFile("testdata/legacy_upgrade_empty_partial.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := Db.Exec(string(fixture)).Error; err != nil {
		t.Fatal(err)
	}
	for run := 0; run < 2; run++ {
		if err := Init(); err != nil {
			t.Fatalf("startup %d: %v", run, err)
		}
	}
}

func TestLegacyPortMissingOwnership(t *testing.T) {
	t.Cleanup(setupIsolatedTestDB(t))
	if err := Db.Exec(`CREATE TABLE ports (id bigserial PRIMARY KEY, port_no bigint NOT NULL UNIQUE);
INSERT INTO ports (port_no) VALUES (8080), (8081)`).Error; err != nil {
		t.Fatal(err)
	}
	for run := 0; run < 2; run++ {
		err := Init()
		if err == nil || !strings.Contains(err.Error(), "ports.challenge_id is missing") || !strings.Contains(err.Error(), "restore allocation") {
			t.Fatalf("startup %d: expected actionable ownership error, got %v", run, err)
		}
		var count int64
		if err := Db.Table("ports").Count(&count).Error; err != nil || count != 2 {
			t.Fatalf("lost allocations: %d, %v", count, err)
		}
		if Db.Migrator().HasColumn("ports", "server") {
			t.Fatal("failed migration was not rolled back")
		}
	}
}

func TestLegacyNotificationTitleConstraintRemoval(t *testing.T) {
	t.Cleanup(setupIsolatedTestDB(t))
	if err := Db.Exec(`CREATE TABLE notifications (id bigserial PRIMARY KEY, title text NOT NULL UNIQUE, description text NOT NULL);
INSERT INTO notifications (title, description) VALUES ('Notice', 'original')`).Error; err != nil {
		t.Fatal(err)
	}
	for run := 0; run < 2; run++ {
		if err := migrateLegacyData(Db); err != nil {
			t.Fatal(err)
		}
		if err := Db.AutoMigrate(&Notification{}); err != nil {
			t.Fatal(err)
		}
	}
	if err := AddNotification(&Notification{Title: "Notice", Description: "another announcement"}); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := Db.Model(&Notification{}).Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("notification count %d: %v", count, err)
	}
}
