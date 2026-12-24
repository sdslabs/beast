package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/core/cache"
	"github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	"github.com/sdslabs/beastv4/core/manager"
	"github.com/sdslabs/beastv4/pkg/auth"
	"github.com/sdslabs/beastv4/pkg/cr"
	"github.com/sdslabs/beastv4/utils"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

const testSSHKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4f"

func TestAcquireCheckAllowsOneCheckPerUserAndChallenge(t *testing.T) {
	release, ok := acquireCheck(1, 2)
	if !ok {
		t.Fatal("first check was refused")
	}
	if _, ok := acquireCheck(1, 2); ok {
		t.Fatal("second check ran at the same time")
	}
	for _, other := range []checkKey{{1, 3}, {2, 2}} {
		releaseOther, ok := acquireCheck(other.userID, other.challengeID)
		if !ok {
			t.Fatalf("unrelated check %v was refused", other)
		}
		releaseOther()
	}
	release()
	activeChecks.Range(func(key, _ any) bool {
		t.Fatalf("finished check %v was kept", key)
		return false
	})
}

func TestNewRoutesRequireAuthentication(t *testing.T) {
	previous := config.Cfg
	config.Cfg = &config.BeastConfig{}
	t.Cleanup(func() { config.Cfg = previous })
	router := initGinRouter()
	for path, method := range map[string]string{"/api/check/challenge": http.MethodPost, "/auth/ssh-key": http.MethodPut} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(method, path, nil))
		if response.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without a token: %d", method, path, response.Code)
		}
	}
}

// Requires throwaway PostgreSQL and Redis stores; the checker itself is faked.
func TestCheckChallengeAndSSHKey(t *testing.T) {
	dsn, addr := os.Getenv("BEAST_TEST_PG_DSN"), os.Getenv("BEAST_TEST_REDIS_ADDR")
	if dsn == "" || addr == "" {
		t.Skip("requires BEAST_TEST_PG_DSN and BEAST_TEST_REDIS_ADDR")
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := gorm.Open(postgres.Open(dsn))
	check(err)
	sqlDB, err := db.DB()
	check(err)
	sqlDB.SetMaxOpenConns(1)
	schema := fmt.Sprintf("beast_check_%d", time.Now().UnixNano())
	check(db.Exec("CREATE SCHEMA " + schema).Error)
	check(db.Exec("SET search_path TO " + schema).Error)
	redisDB, _ := strconv.Atoi(os.Getenv("BEAST_TEST_REDIS_DB"))
	oldDB, oldMux, oldCache, oldLock := database.Db, database.DBMux, cache.Cache, cache.CacheMutex
	oldCfg, oldChecker := config.Cfg, runChallengeChecker
	client := redis.NewClient(&redis.Options{Addr: addr, DB: redisDB,
		Username: os.Getenv("BEAST_TEST_REDIS_USER"), Password: os.Getenv("BEAST_TEST_REDIS_PASSWORD")})
	database.Db, database.DBMux, cache.Cache, cache.CacheMutex = db, &sync.RWMutex{}, client, &sync.RWMutex{}
	config.Cfg = &config.BeastConfig{}
	t.Cleanup(func() {
		database.Db, database.DBMux, cache.Cache, cache.CacheMutex = oldDB, oldMux, oldCache, oldLock
		config.Cfg, runChallengeChecker = oldCfg, oldChecker
		_ = db.Exec("DROP SCHEMA " + schema + " CASCADE").Error
		_ = sqlDB.Close()
		_ = client.Close()
	})
	auth.Init(1, 32, 3600, "test", "test-secret", []string{"author"}, []string{"admin"}, []string{"contestant"})
	check(database.Init())

	player := func(name string) (database.User, string) {
		model, err := auth.CreateModel(name, "correct horse battery", core.USER_ROLES["contestant"])
		check(err)
		user := database.User{Name: name, Email: name + "@example.com", AuthModel: model}
		check(db.Create(&user).Error)
		token, err := auth.GenerateJWT(user.AuthModel)
		check(err)
		return user, token
	}
	alice, aliceToken := player("alice")
	bob, bobToken := player("bob")

	router := initGinRouter()
	request := func(method, path, token string, form url.Values) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		return response.Code, response.Body.String()
	}

	// SSH key
	if code, body := request("PUT", "/auth/ssh-key", aliceToken, url.Values{"ssh-key": {`command="id" ` + testSSHKey}}); code != 400 {
		t.Fatalf("key with options: %d %s", code, body)
	}
	if code, body := request("PUT", "/auth/ssh-key", aliceToken, url.Values{"ssh-key": {testSSHKey + " alice@laptop"}}); code != 200 {
		t.Fatalf("set key: %d %s", code, body)
	}
	var stored, other database.User
	check(db.First(&stored, alice.ID).Error)
	check(db.First(&other, bob.ID).Error)
	if stored.SshKey != testSSHKey || other.SshKey != "" {
		t.Fatalf("stored keys: alice %q, bob %q", stored.SshKey, other.SshKey)
	}
	if stored.Username != alice.Username || string(stored.Password) != string(alice.Password) || stored.Role != alice.Role ||
		string(stored.Salt) != string(alice.Salt) || stored.Email != alice.Email {
		t.Fatal("setting a key changed other columns")
	}

	// Check
	newChallenge := func(name, checkerImage string, limit int) database.Challenge {
		challenge := database.Challenge{Name: name, Format: "service", AuthorID: alice.ID, Points: 100, Instanced: true,
			CheckerImageId: checkerImage, MaxAttemptLimit: limit, Status: core.DEPLOY_STATUS["deployed"]}
		check(db.Create(&challenge).Error)
		return challenge
	}
	sad, plain := newChallenge(schema+"-sad", "checker-image", 2), newChallenge(schema+"-plain", "", -1)
	newInstance := func(id, challenge string, owner database.User) string {
		id = schema + id
		data, err := json.Marshal(cache.Instance{InstanceID: id, ChallengeName: challenge, UserID: fmt.Sprint(owner.ID), Username: owner.Username})
		check(err)
		check(client.Set(context.Background(), utils.InstanceToKey(id), data, time.Minute).Err())
		t.Cleanup(func() { client.Del(context.Background(), utils.InstanceToKey(id)) })
		return id
	}
	mine := newInstance("mine", sad.Name, alice)
	mineElsewhere := newInstance("elsewhere", plain.Name, alice)

	runs := 0
	var result cr.ExecResult
	var checkerErr error
	runChallengeChecker = func(challenge *database.Challenge, instance *cache.Instance) (cr.ExecResult, error) {
		runs++
		if challenge.ID != sad.ID || instance.InstanceID != mine {
			t.Errorf("checker ran for %s on %s", challenge.Name, instance.InstanceID)
		}
		if code, _ := request("POST", "/api/check/challenge", aliceToken, url.Values{"chall_id": {fmt.Sprint(sad.ID)}, "instance_id": {mine}}); code != 409 {
			t.Errorf("concurrent check: %d", code)
		}
		return result, checkerErr
	}
	expect := func(name, token string, challenge any, instance string, wantCode int, wantSuccess bool, wantRuns int) {
		t.Helper()
		runs = 0
		code, body := request("POST", "/api/check/challenge", token, url.Values{"chall_id": {fmt.Sprint(challenge)}, "instance_id": {instance}})
		if code != wantCode || runs != wantRuns || strings.Contains(body, `"success":true`) != wantSuccess {
			t.Fatalf("%s: %d %s after %d runs", name, code, body, runs)
		}
		if strings.Contains(body, "secret") {
			t.Fatalf("%s: checker output reached the player: %s", name, body)
		}
	}
	tries := func(want uint) {
		t.Helper()
		var attempt database.UserChallenges
		if err := db.Where("user_id = ? AND challenge_id = ?", alice.ID, sad.ID).Limit(1).Find(&attempt).Error; err != nil || attempt.Tries != want {
			t.Fatalf("tries = %d, %v; want %d", attempt.Tries, err, want)
		}
	}
	expect("bad id", aliceToken, "x", mine, 400, false, 0)
	expect("no instance", aliceToken, sad.ID, "", 400, false, 0)
	expect("unknown challenge", aliceToken, 9999, mine, 404, false, 0)
	expect("unknown instance", aliceToken, sad.ID, schema+"none", 404, false, 0)
	expect("other player's instance", bobToken, sad.ID, mine, 403, false, 0)
	expect("other challenge's instance", aliceToken, sad.ID, mineElsewhere, 400, false, 0)
	expect("no checker", aliceToken, plain.ID, mineElsewhere, 400, false, 0)
	tries(0)

	// The configured flag must not be a second way to solve a checker challenge,
	// even while its checker image is missing.
	check(db.Model(&database.Challenge{}).Where("id IN ?", []uint{sad.ID, plain.ID}).Update("flag", "FLAG{unused}").Error)
	submit := func(challenge uint) (int, string) {
		return request("POST", "/api/submit/challenge", aliceToken, url.Values{"chall_id": {fmt.Sprint(challenge)}, "flag": {"FLAG{unused}"}})
	}
	runs = 0
	for _, columns := range []map[string]any{
		{"checker_image_id": "checker-image", "has_checker": false},
		{"checker_image_id": "", "has_checker": true},
		{"checker_image_id": "checker-image", "has_checker": true},
	} {
		check(db.Model(&database.Challenge{}).Where("id = ?", sad.ID).Updates(columns).Error)
		if code, body := submit(sad.ID); code != 400 || !strings.Contains(body, "checking your instance") {
			t.Fatalf("flag of a checker challenge with %v: %d %s", columns, code, body)
		}
	}
	tries(0)
	check(db.First(&stored, alice.ID).Error)
	if runs != 0 || stored.Score != 0 {
		t.Fatalf("flag submission ran %d checks and scored %d", runs, stored.Score)
	}

	checkerErr = errors.New("secret docker error")
	expect("broken checker", aliceToken, sad.ID, mine, 500, false, 1)
	tries(0)
	checkerErr = errors.Join(manager.ErrCheckInterrupted, errors.New("secret docker error"))
	expect("instance torn down", aliceToken, sad.ID, mine, 409, false, 1)
	tries(0)
	checkerErr, result = nil, cr.ExecResult{ExitCode: 1, Stdout: "secret hint"}
	expect("unsolved", aliceToken, sad.ID, mine, 200, false, 1)
	tries(1)
	result = cr.ExecResult{}
	expect("solved", aliceToken, sad.ID, mine, 200, true, 1)
	tries(2)
	expect("already solved", aliceToken, sad.ID, mine, 200, false, 0)
	check(db.First(&stored, alice.ID).Error)
	if stored.Score != 100 {
		t.Fatalf("score = %d, want 100", stored.Score)
	}
	if code, body := submit(plain.ID); code != 200 || !strings.Contains(body, `"success":true`) {
		t.Fatalf("flag of an ordinary challenge: %d %s", code, body)
	}

	check(db.Model(&database.UserChallenges{}).Where("user_id = ?", alice.ID).Update("solved", false).Error)
	expect("attempts used up", aliceToken, sad.ID, mine, 200, false, 0)
}
