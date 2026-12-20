package database

import "fmt"

func SetChallengeRelations(challenge *Challenge, tags []*Tag, users []*User) error {
	if challenge == nil || challenge.ID == 0 {
		return fmt.Errorf("persisted challenge is required")
	}
	for _, user := range users {
		if user == nil || user.ID == 0 {
			return fmt.Errorf("persisted challenge manager is required")
		}
	}

	DBMux.Lock()
	defer DBMux.Unlock()
	tx := Db.Begin()
	if tx.Error != nil {
		return tx.Error
	}
	if err := tx.Model(challenge).Association("Tags").Replace(tags); err != nil {
		tx.Rollback()
		return fmt.Errorf("set challenge tags: %w", err)
	}
	if err := tx.Model(challenge).Association("Users").Replace(users); err != nil {
		tx.Rollback()
		return fmt.Errorf("set challenge managers: %w", err)
	}
	return tx.Commit().Error
}
