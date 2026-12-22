package database

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"gorm.io/gorm/clause"
)

func setupOTPResetTest(t *testing.T) (User, time.Time) {
	t.Helper()
	cleanup := setupIsolatedTestDB(t)
	t.Cleanup(cleanup)
	if err := Db.AutoMigrate(&User{}, &OTP{}); err != nil {
		t.Fatal(err)
	}
	return createSubmissionTestUser(t, "reset-user"), time.Now()
}

func issueVerifiedResetGrant(t *testing.T, user User, purpose string, now time.Time) string {
	t.Helper()
	hash := []byte("test-code-hash")
	if err := IssueOTP(user.Email, purpose, hash, now, now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	grant, err := VerifyOTPCodeGrant(user.Email, purpose, hash, now)
	if err != nil || grant == "" {
		t.Fatalf("verify grant: %q, %v", grant, err)
	}
	if _, err := VerifyOTPCodeGrant(user.Email, purpose, hash, now); !errors.Is(err, ErrOTPInvalid) {
		t.Fatalf("OTP verification replay: %v", err)
	}
	return grant
}

func assertResetPassword(t *testing.T, user User, password []byte) {
	t.Helper()
	var current User
	if err := Db.First(&current, user.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(current.Password, password) {
		t.Fatalf("password = %q, want %q", current.Password, password)
	}
}

func TestOTPResetExactGrantReplayAndLaterGrant(t *testing.T) {
	user, now := setupOTPResetTest(t)
	grantA := issueVerifiedResetGrant(t, user, "password_reset", now)
	if err := ResetPasswordWithOTP(&user, "different-grant", []byte("wrong"), []byte("salt"), now); !errors.Is(err, ErrOTPInvalid) {
		t.Fatalf("mismatched grant: %v", err)
	}
	assertResetPassword(t, user, nil)
	if err := ResetPasswordWithOTP(&user, grantA, []byte("password-a"), []byte("salt-a"), now); err != nil {
		t.Fatal(err)
	}
	if err := ResetPasswordWithOTP(&user, grantA, []byte("replay"), nil, now); !errors.Is(err, ErrOTPInvalid) {
		t.Fatalf("reset replay: %v", err)
	}
	grantB := issueVerifiedResetGrant(t, user, "password_reset", now.Add(2*time.Minute))
	if grantA == grantB {
		t.Fatal("grant identity reused")
	}
	if err := ResetPasswordWithOTP(&user, grantA, []byte("old-token"), nil, now.Add(2*time.Minute)); !errors.Is(err, ErrOTPInvalid) {
		t.Fatalf("grant B reauthorized token A: %v", err)
	}
	assertResetPassword(t, user, []byte("password-a"))
	if err := ResetPasswordWithOTP(&user, grantB, []byte("password-b"), []byte("salt-b"), now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	assertResetPassword(t, user, []byte("password-b"))
}

func TestOTPResetReplacementInvalidatesUnconsumedGrant(t *testing.T) {
	user, now := setupOTPResetTest(t)
	grantA := issueVerifiedResetGrant(t, user, "password_reset", now)
	grantB := issueVerifiedResetGrant(t, user, "password_reset", now.Add(2*time.Minute))
	if err := ResetPasswordWithOTP(&user, grantA, []byte("old-token"), nil, now.Add(2*time.Minute)); !errors.Is(err, ErrOTPInvalid) {
		t.Fatalf("replaced grant accepted: %v", err)
	}
	if err := ResetPasswordWithOTP(&user, grantB, []byte("new-token"), nil, now.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
}

func TestOTPResetPasswordFailureRollsBackGrant(t *testing.T) {
	user, now := setupOTPResetTest(t)
	grant := issueVerifiedResetGrant(t, user, "password_reset", now)
	if err := Db.Exec(`ALTER TABLE users ADD CONSTRAINT reject_password CHECK (password IS NULL)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := ResetPasswordWithOTP(&user, grant, []byte("new-password"), []byte("new-salt"), now); err == nil {
		t.Fatal("password update unexpectedly succeeded")
	}
	entry, err := QueryOTPEntry(user.Email)
	if err != nil || !entry.Verified || entry.GrantID != grant {
		t.Fatalf("failed password write consumed grant: %+v, %v", entry, err)
	}
	assertResetPassword(t, user, nil)
	if err := Db.Exec(`ALTER TABLE users DROP CONSTRAINT reject_password`).Error; err != nil {
		t.Fatal(err)
	}
	if err := ResetPasswordWithOTP(&user, grant, []byte("retry-password"), []byte("retry-salt"), now); err != nil {
		t.Fatalf("retry after failed write: %v", err)
	}
}

func TestOTPResetWaitsForLockedGrantReplacement(t *testing.T) {
	user, now := setupOTPResetTest(t)
	grant := issueVerifiedResetGrant(t, user, "password_reset", now)
	// Model another process replacing the grant. It does not share DBMux.
	tx := Db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	var entry OTP
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&entry, "email = ?", user.Email).Error; err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- ResetPasswordWithOTP(&user, grant, []byte("stale-password"), nil, now) }()
	select {
	case err := <-result:
		t.Fatalf("reset did not wait for OTP row lock: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if err := tx.Model(&entry).Update("grant_id", "replacement-grant").Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit().Error; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if !errors.Is(err, ErrOTPInvalid) {
			t.Fatalf("accepted grant replaced by another transaction: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reset did not finish after row lock release")
	}
	assertResetPassword(t, user, nil)
}

func TestOTPResetRejectsRegistrationAndExpiry(t *testing.T) {
	user, now := setupOTPResetTest(t)
	grant := issueVerifiedResetGrant(t, user, "registration", now)
	if err := ResetPasswordWithOTP(&user, grant, []byte("wrong-purpose"), nil, now); !errors.Is(err, ErrOTPInvalid) {
		t.Fatalf("registration grant accepted: %v", err)
	}
	grant = issueVerifiedResetGrant(t, user, "password_reset", now.Add(2*time.Minute))
	if err := ResetPasswordWithOTP(&user, grant, []byte("expired"), nil, now.Add(7*time.Minute)); !errors.Is(err, ErrOTPInvalid) {
		t.Fatalf("expired grant accepted: %v", err)
	}
	assertResetPassword(t, user, nil)
}
