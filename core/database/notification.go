package database

import (
	"fmt"

	"gorm.io/gorm"
)

type Notification struct {
	gorm.Model

	Title       string `gorm:"not null;unique"`
	Description string `gorm:"not null"`
}

// Create an entry for the notification in the Notification table
// It returns an error if anything wrong happen during the
// transaction.
func AddNotification(notification *Notification) error {
	DBMux.Lock()
	defer DBMux.Unlock()

	return Db.FirstOrCreate(notification, *notification).Error
}

// Remove entry for the notification in the Notification table
func DeleteNotification(notification *Notification) error {
	DBMux.Lock()
	defer DBMux.Unlock()

	return Db.Unscoped().Delete(notification).Error
}

// Queries all the challenges entries where the column represented by key
// have the value in value.
func QueryNotificationEntries(key string, value string) ([]Notification, error) {
	column, err := validatedQueryColumn(key, "id")
	if err != nil {
		return nil, err
	}
	queryKey := fmt.Sprintf("%s = ?", column)

	var notifications []Notification

	DBMux.RLock()
	defer DBMux.RUnlock()

	tx := Db.Where(queryKey, value).Find(&notifications)
	return notifications, tx.Error
}

// Using the column value in key and value in value get the first
// result of the query.
func QueryFirstNotificationEntry(key string, value string) (Notification, error) {
	notifications, err := QueryNotificationEntries(key, value)
	if err != nil {
		return Notification{}, err
	}

	if len(notifications) == 0 {
		return Notification{}, nil
	}

	return notifications[0], nil
}

// Query Notification table to get all the entries in the table
func QueryAllNotification() ([]Notification, error) {
	var notifications []Notification

	DBMux.RLock()
	defer DBMux.RUnlock()

	tx := Db.Find(&notifications)

	return notifications, tx.Error
}

// Update an entry for the notification in the Notification table
func UpdateNotification(notify *Notification, m map[string]interface{}) error {

	DBMux.Lock()
	defer DBMux.Unlock()

	return Db.Model(notify).Updates(m).Error
}
