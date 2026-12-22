package database

import (
	"crypto/subtle"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/sdslabs/beastv4/pkg/auth"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrOTPRateLimited = errors.New("OTP was requested too recently")
	ErrOTPInvalid     = errors.New("invalid OTP")
	ErrOTPExpired     = errors.New("OTP expired")
	ErrOTPAttempts    = errors.New("too many OTP attempts")
)

const (
	otpResendCooldown = time.Minute
	maxOTPAttempts    = 5
)

type OTP struct {
	Email    string `gorm:"primaryKey"`
	Expiry   time.Time
	Verified bool
	Purpose  string
	CodeHash []byte
	Attempts uint
	SentAt   time.Time
	GrantID  string
}

func IssueOTP(email, purpose string, codeHash []byte, now, expiry time.Time) error {
	DBMux.Lock()
	defer DBMux.Unlock()

	return Db.Transaction(func(tx *gorm.DB) error {
		var entry OTP
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("email = ?", email).First(&entry).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil && !entry.SentAt.IsZero() && now.Before(entry.SentAt.Add(otpResendCooldown)) {
			return ErrOTPRateLimited
		}

		entry.Email = email
		entry.Purpose = purpose
		entry.CodeHash = append([]byte(nil), codeHash...)
		entry.Expiry = expiry
		entry.SentAt = now
		entry.Attempts = 0
		entry.Verified = false
		entry.GrantID = ""
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return tx.Create(&entry).Error
		}
		return tx.Save(&entry).Error
	})
}

func VerifyOTPCode(email, purpose string, codeHash []byte, now time.Time) error {
	_, err := VerifyOTPCodeGrant(email, purpose, codeHash, now)
	return err
}

// VerifyOTPCodeGrant returns the identity of this verification while the OTP row
// is locked. A later issuance or verification cannot substitute a different grant.
func VerifyOTPCodeGrant(email, purpose string, codeHash []byte, now time.Time) (string, error) {
	DBMux.Lock()
	defer DBMux.Unlock()

	var result error
	var grant string
	err := Db.Transaction(func(tx *gorm.DB) error {
		var entry OTP
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("email = ?", email).First(&entry).Error; err != nil {
			return err
		}
		switch {
		case entry.Verified || entry.Purpose != purpose || len(entry.CodeHash) == 0:
			result = ErrOTPInvalid
		case now.After(entry.Expiry):
			result = ErrOTPExpired
		case entry.Attempts >= maxOTPAttempts:
			result = ErrOTPAttempts
		case subtle.ConstantTimeCompare(entry.CodeHash, codeHash) != 1:
			entry.Attempts++
			result = ErrOTPInvalid
			return tx.Model(&entry).Update("attempts", entry.Attempts).Error
		default:
			id, err := uuid.NewRandom()
			if err != nil {
				return err
			}
			grant = id.String()
			result = nil
			return tx.Model(&entry).Updates(map[string]interface{}{
				"verified":  true,
				"grant_id":  grant,
				"code_hash": []byte(nil),
			}).Error
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return grant, result
}

// ResetPasswordWithOTP consumes only the verified password-reset grant named by
// the token. The row lock serializes issuance/verification/consumption across
// processes; the password write and deletion either both commit or both roll back.
func ResetPasswordWithOTP(user *User, grant string, password, salt []byte, now time.Time) error {
	if user == nil || user.ID == 0 || grant == "" {
		return ErrOTPInvalid
	}
	DBMux.Lock()
	defer DBMux.Unlock()

	return Db.Transaction(func(tx *gorm.DB) error {
		var entry OTP
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("email = ?", user.Email).First(&entry).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrOTPInvalid
			}
			return err
		}
		if !entry.Verified || entry.Purpose != "password_reset" || entry.GrantID != grant || !now.Before(entry.Expiry) {
			return ErrOTPInvalid
		}
		var current User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, user.ID).Error; err != nil {
			return err
		}
		if current.Username != user.Username || current.Email != user.Email || current.Role != user.Role || !auth.UserStatusAllowsAccess(current.Status) {
			return ErrOTPInvalid
		}
		update := tx.Model(&current).Updates(map[string]interface{}{"password": password, "salt": salt})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return ErrOTPInvalid
		}
		return tx.Delete(&entry).Error
	})
}

func DeleteOTPEntry(email string) error {
	DBMux.Lock()
	defer DBMux.Unlock()
	return Db.Delete(&OTP{}, "email = ?", email).Error
}

func ConsumeVerifiedOTP(email, purpose string, now time.Time) error {
	DBMux.Lock()
	defer DBMux.Unlock()

	return Db.Transaction(func(tx *gorm.DB) error {
		var entry OTP
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("email = ?", email).First(&entry).Error; err != nil {
			return err
		}
		if !entry.Verified || entry.Purpose != purpose || now.After(entry.Expiry) {
			return ErrOTPInvalid
		}
		return tx.Delete(&entry).Error
	})
}

func QueryOTPEntry(email string) (OTP, error) {
	var otpEntry OTP

	DBMux.RLock()
	defer DBMux.RUnlock()

	tx := Db.Where("email = ?", email).First(&otpEntry)

	return otpEntry, tx.Error
}
