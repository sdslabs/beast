package database

import (
	"fmt"

	"gorm.io/gorm"
)

// migrateLegacyData runs before AutoMigrate: model-declared unique indexes must
// not be created until old data and constraints have been reconciled. All work
// is scoped to existing tables in the connection's search_path, including on
// repeat startups. Fresh installations have nothing to reconcile.
func migrateLegacyData(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		// Without both relationship keys there is no safe grouping: leave
		// every row intact and let AutoMigrate add the missing nullable keys.
		if tx.Migrator().HasTable("user_challenges") &&
			tx.Migrator().HasColumn("user_challenges", "user_id") &&
			tx.Migrator().HasColumn("user_challenges", "challenge_id") {
			if err := execLegacyStatements(tx, []string{
				`LOCK TABLE user_challenges IN ACCESS EXCLUSIVE MODE`,
				// Missing attempt/solve information must not manufacture attempts
				// or award solves. Unknown timestamps stay NULL; IDs break ties.
				`ALTER TABLE user_challenges ADD COLUMN IF NOT EXISTS id bigserial`,
				`ALTER TABLE user_challenges ADD COLUMN IF NOT EXISTS tries bigint NOT NULL DEFAULT 0`,
				`ALTER TABLE user_challenges ADD COLUMN IF NOT EXISTS solved boolean NOT NULL DEFAULT false`,
				`ALTER TABLE user_challenges ADD COLUMN IF NOT EXISTS created_at timestamptz`,
			}); err != nil {
				return err
			}
			// Retain the earliest winning solve (including its flag, cheating
			// status and timestamp), or earliest attempt when none solved.
			// Sum attempts without changing scores or awarding another solve.
			// NULL relationship keys do not establish identity, even on a
			// repeat startup after AutoMigrate adds a formerly missing key.
			if err := tx.Exec(`
WITH ranked AS (
 SELECT id, SUM(tries) OVER (PARTITION BY user_id, challenge_id) AS total_tries,
 ROW_NUMBER() OVER (PARTITION BY user_id, challenge_id ORDER BY solved DESC, created_at ASC, id ASC) AS rn
 FROM user_challenges WHERE user_id IS NOT NULL AND challenge_id IS NOT NULL
)
UPDATE user_challenges uc SET tries = ranked.total_tries
FROM ranked WHERE uc.id = ranked.id AND ranked.rn = 1`).Error; err != nil {
				return fmt.Errorf("merge legacy submission attempts: %w", err)
			}
			if err := tx.Exec(`
WITH ranked AS (
 SELECT id, ROW_NUMBER() OVER (PARTITION BY user_id, challenge_id ORDER BY solved DESC, created_at ASC, id ASC) AS rn
 FROM user_challenges WHERE user_id IS NOT NULL AND challenge_id IS NOT NULL
)
DELETE FROM user_challenges uc USING ranked WHERE uc.id = ranked.id AND ranked.rn > 1`).Error; err != nil {
				return fmt.Errorf("consolidate legacy submissions: %w", err)
			}
		}

		if tx.Migrator().HasTable("ports") {
			statements := []string{
				`LOCK TABLE ports IN ACCESS EXCLUSIVE MODE`,
				`ALTER TABLE ports ADD COLUMN IF NOT EXISTS server text NOT NULL DEFAULT ''`,
				`ALTER TABLE ports DROP CONSTRAINT IF EXISTS uni_ports_port_no`,
				`ALTER TABLE ports DROP CONSTRAINT IF EXISTS ports_port_no_key`,
				`DROP INDEX IF EXISTS idx_ports_port_no`,
				`DROP INDEX IF EXISTS uix_ports_port_no`,
			}
			if err := execLegacyStatements(tx, statements); err != nil {
				return err
			}
			// A populated allocation table needs real ownership and port
			// numbers. Zero/default values would invent invalid allocations.
			for _, column := range []string{"challenge_id", "port_no"} {
				if !tx.Migrator().HasColumn("ports", column) {
					var populated bool
					if err := tx.Raw(`SELECT EXISTS (SELECT 1 FROM ports)`).Scan(&populated).Error; err != nil {
						return err
					}
					if populated {
						return fmt.Errorf("ports.%s is missing on a populated legacy table; restore allocation ownership/port data before retrying startup", column)
					}
				}
			}
			if tx.Migrator().HasColumn("ports", "challenge_id") &&
				tx.Migrator().HasTable("challenges") &&
				tx.Migrator().HasColumn("challenges", "id") &&
				tx.Migrator().HasColumn("challenges", "server_deployed") {
				if err := tx.Exec(`UPDATE ports SET server = COALESCE(challenges.server_deployed, '') FROM challenges
WHERE ports.challenge_id = challenges.id AND (ports.server = '' OR ports.server IS NULL)`).Error; err != nil {
					return fmt.Errorf("backfill legacy port workers: %w", err)
				}
			}
		}

		if tx.Migrator().HasTable("challenges") {
			if err := execLegacyStatements(tx, []string{
				`LOCK TABLE challenges IN ACCESS EXCLUSIVE MODE`,
				`ALTER TABLE challenges DROP CONSTRAINT IF EXISTS uni_challenges_container_id`,
				`ALTER TABLE challenges DROP CONSTRAINT IF EXISTS challenges_container_id_key`,
				`ALTER TABLE challenges DROP CONSTRAINT IF EXISTS uni_challenges_image_id`,
				`ALTER TABLE challenges DROP CONSTRAINT IF EXISTS challenges_image_id_key`,
				`DROP INDEX IF EXISTS idx_challenges_container_id`,
				`DROP INDEX IF EXISTS uix_challenges_container_id`,
				`DROP INDEX IF EXISTS idx_challenges_image_id`,
				`DROP INDEX IF EXISTS uix_challenges_image_id`,
			}); err != nil {
				return err
			}
			if tx.Migrator().HasColumn("challenges", "image_id") {
				// Use a literal prefix, not LIKE's underscore wildcard.
				if err := tx.Exec(`UPDATE challenges SET image_id = '' WHERE left(image_id, 9) = 'IMAGE_NA_'`).Error; err != nil {
					return fmt.Errorf("clear legacy image placeholders: %w", err)
				}
			}
		}

		// Notifications are addressed by ID, not title. Preserve every row,
		// including soft-deleted history, rather than renaming or deleting it.
		if tx.Migrator().HasTable("notifications") {
			return execLegacyStatements(tx, []string{
				`ALTER TABLE notifications DROP CONSTRAINT IF EXISTS uni_notifications_title`,
				`ALTER TABLE notifications DROP CONSTRAINT IF EXISTS notifications_title_key`,
				`DROP INDEX IF EXISTS idx_notifications_title`,
				`DROP INDEX IF EXISTS uix_notifications_title`,
			})
		}
		return nil
	})
}

func execLegacyStatements(tx *gorm.DB, statements []string) error {
	for _, statement := range statements {
		if err := tx.Exec(statement).Error; err != nil {
			return fmt.Errorf("upgrade legacy database: %w", err)
		}
	}
	return nil
}
