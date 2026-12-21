package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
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
	workerpool "github.com/sdslabs/beastv4/pkg/workerpool"
	"github.com/sdslabs/beastv4/utils"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Requires dedicated test stores and a local python:3.12-slim-bookworm image.
func TestPlayerInstanceLifecycle(t *testing.T) {
	dsn, addr := os.Getenv("BEAST_TEST_PG_DSN"), os.Getenv("BEAST_TEST_REDIS_ADDR")
	if os.Getenv("BEAST_TEST_DOCKER") != "1" || dsn == "" || addr == "" {
		t.Skip("requires Docker, PostgreSQL and Redis")
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := gorm.Open(postgres.Open(dsn))
	check(err)
	sql, err := db.DB()
	check(err)
	defer sql.Close()
	sql.SetMaxOpenConns(1)
	schema := fmt.Sprintf("beast_%d", time.Now().UnixNano())
	check(db.Exec("CREATE SCHEMA " + schema).Error)
	defer db.Exec("DROP SCHEMA " + schema + " CASCADE")
	check(db.Exec("SET search_path TO " + schema).Error)
	oldDB, oldMux, oldCache, oldLock := database.Db, database.DBMux, cache.Cache, cache.CacheMutex
	oldDir, oldCfg := core.BEAST_GLOBAL_DIR, config.Cfg
	defer func() {
		database.Db, database.DBMux, cache.Cache, cache.CacheMutex = oldDB, oldMux, oldCache, oldLock
		core.BEAST_GLOBAL_DIR, config.Cfg = oldDir, oldCfg
	}()
	dbNo := 0
	if raw := os.Getenv("BEAST_TEST_REDIS_DB"); raw != "" {
		dbNo, err = strconv.Atoi(raw)
		check(err)
	}
	cache.Cache = redis.NewClient(&redis.Options{Addr: addr, DB: dbNo,
		Username: os.Getenv("BEAST_TEST_REDIS_USER"), Password: os.Getenv("BEAST_TEST_REDIS_PASSWORD")})
	defer cache.Cache.Close()
	cache.CacheMutex = &sync.RWMutex{}
	database.Db = db
	core.BEAST_GLOBAL_DIR = t.TempDir()
	config.Cfg = &config.BeastConfig{CPUShares: 512, CPUsLimit: .5, Memory: 256 << 20, PidsLimit: 100,
		AvailableServers: map[string]config.AvailableServer{schema: {Active: true, Host: core.LOCALHOST, PortRange: "18210:18211"}},
		InstanceConfig:   config.InstanceConfig{DefaultExpiration: 900, MaxExtension: 30, MaxInstancesPerUser: 1}}
	config.Cfg.InstanceConfig.Validate()
	auth.Init(1, 32, 3600, "test", "test-secret", []string{"author"}, []string{"admin"}, []string{"contestant"})
	check(database.Init())
	token := func(name, role string) string {
		u := database.User{Name: name, Email: name + "@example.com", AuthModel: auth.AuthModel{Username: name, Role: role}}
		check(db.Create(&u).Error)
		jwt, err := auth.GenerateJWT(u.AuthModel)
		check(err)
		return jwt
	}
	token("author", "author")
	alice, bob := token("alice", "contestant"), token("bob", "contestant")
	dir := filepath.Join(t.TempDir(), schema)
	check(os.Mkdir(dir, 0700))
	check(os.WriteFile(filepath.Join(dir, "beast.toml"), []byte(fmt.Sprintf(`[author]
name = "author"
email = "author@example.com"
[challenge.metadata]
name = "%s"
type = "bare"
instanced = true
flag = "flag{private}"
points = 100
tags = ["lab"]
[challenge.env]
ports = [8080,8081]
default_port = 8081
`, schema)), 0600))
	check(os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte("FROM python:3.12-slim-bookworm\nCMD [\"python\",\"-m\",\"http.server\",\"8081\"]\n"), 0600))
	defer cr.RemoveImage(utils.EncodeID(schema) + ":latest")
	check(manager.StartDeployPipeline(dir, false, false, false))
	router := initGinRouter()
	request := func(method, path, jwt string, status int, dst any) {
		t.Helper()
		req := httptest.NewRequest(method, "/api/"+path, nil)
		req.Header.Set("Authorization", "Bearer "+jwt)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		if dst != nil {
			check(json.Unmarshal(w.Body.Bytes(), dst))
		}
	}
	path := "instances/" + schema
	var profile UserResp
	request("GET", "info/user/alice", alice, 200, &profile)
	if profile.Email != "alice@example.com" {
		t.Fatal("missing own email")
	}
	request("GET", "info/user/alice", bob, 200, &profile)
	var players []UsersResp
	request("GET", "info/users", bob, 200, &players)
	if profile.Email != "" || len(players) != 2 || players[0].Email != "" || players[1].Email != "" {
		t.Fatal("contestant can read other players' emails")
	}
	var challengeID uint
	for _, filter := range []string{"author&value=author", "score&value=100", "tag&value=lab"} {
		var list []ChallengeMetadata
		request("GET", "info/challenges?filter="+filter, alice, 200, &list)
		if len(list) != 1 || list[0].Name != schema || !list[0].Instanced || list[0].InstanceExpiration != 900 {
			t.Fatalf("filter %s: %+v", filter, list)
		}
		challengeID = list[0].ChallId
	}
	checkService := func(port uint32) {
		t.Helper()
		client := http.Client{Timeout: time.Second}
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/", port))
			if err == nil {
				resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					return
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("no HTTP service on advertised default port %d", port)
	}
	var first, extended InstanceResponse
	defer manager.KillChallengeInstances(schema)
	request("POST", path+"/spawn", alice, 200, &first)
	if len(first.Port) != 2 || first.DefaultPort != first.Port[1] || first.ExpiresAt.Sub(first.CreatedAt) != 900*time.Second {
		t.Fatalf("unexpected lease: %+v", first)
	}
	request("POST", path+"/spawn", alice, 409, nil)
	checkService(first.DefaultPort)
	request("DELETE", path, bob, 404, nil)
	for jwt, want := range map[string][]uint32{alice: first.Port, bob: {}} {
		var detail Challenge
		request("GET", "info/challenge/"+schema, jwt, 200, &detail)
		if !detail.Instanced || detail.Ports == nil || !slices.Equal(detail.Ports, want) || len(detail.Assets) != 0 {
			t.Fatalf("wrong challenge detail: %+v, want ports %v", detail, want)
		}
	}
	request("POST", path+"/extend", alice, 200, &extended)
	if extended.ExpiresAt.Sub(first.ExpiresAt) != 30*time.Second {
		t.Fatal("extension cap not enforced")
	}
	form := fmt.Sprintf("chall_id=%d&flag=flag%%7Bprivate%%7D", challengeID)
	req := httptest.NewRequest("POST", "/api/submit/challenge", strings.NewReader(form))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+alice)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	var result FlagSubmitResp
	check(json.Unmarshal(w.Body.Bytes(), &result))
	request("GET", "info/user/alice", alice, 200, &profile)
	if !result.Success || profile.Score != 100 || len(profile.Challenges) != 1 {
		t.Fatalf("solve: %s, player: %+v", w.Body.String(), profile)
	}
	done := make(chan bool, 1)
	previousQueue := manager.Q
	manager.Q = workerpool.InitQueue(1, done)
	defer func() { manager.Q.Stop(); manager.Q = previousQueue }()
	check(manager.RedeployChallenge(schema))
	if err := manager.PurgeChallenge(schema); err == nil {
		t.Fatal("accepted a conflicting purge during redeploy")
	}
	request("GET", "info/challenge/"+schema, alice, 200, nil)
	manager.Q.StartWorkers(&manager.Worker{})
	select {
	case <-done:
		if errs := manager.Q.Errors(); len(errs) > 0 {
			t.Fatal(errs)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("redeploy did not finish")
	}
	var redeployed Challenge
	request("GET", "info/challenge/"+schema, alice, 200, &redeployed)
	if redeployed.ChallId != challengeID || !redeployed.SolveStatus || len(redeployed.Ports) != 0 {
		t.Fatalf("redeploy lost solve or retained player runtime: %+v", redeployed)
	}
	request("GET", path, alice, 404, nil)
	request("POST", path+"/spawn", bob, 200, nil) // only two ports: teardown must release both
	request("DELETE", path, bob, 200, nil)

	// Shared deployments publish the same ports to everyone and free them on stop.
	shared := schema + "-shared"
	sharedDir := filepath.Join(t.TempDir(), shared)
	check(os.Mkdir(sharedDir, 0700))
	check(os.WriteFile(filepath.Join(sharedDir, "beast.toml"), []byte(fmt.Sprintf(`[author]
name = "author"
email = "author@example.com"
[challenge.metadata]
name = "%s"
type = "bare"
flag = "flag{private}"
points = 100
[challenge.env]
ports = [8081]
`, shared)), 0600))
	check(utils.CopyFile(filepath.Join(dir, "Dockerfile"), filepath.Join(sharedDir, "Dockerfile")))
	defer cr.RemoveImage(utils.EncodeID(shared) + ":latest")
	check(manager.StartDeployPipeline(sharedDir, false, false, false))
	var detail Challenge
	request("GET", "info/challenge/"+shared, alice, 200, &detail)
	check(manager.StartUndeployChallenge(shared, false))
	request("GET", "info/challenge/"+shared, alice, 404, nil)
	if detail.Instanced || !slices.Equal(detail.Ports, []uint32{18210}) {
		t.Fatalf("wrong shared deployment: %+v", detail)
	}

	// A non-default filename catches builds that silently use docker-compose.yml.
	name := schema + "-compose"
	dir = filepath.Join(t.TempDir(), name)
	check(os.Mkdir(dir, 0700))
	check(os.WriteFile(filepath.Join(dir, "beast.toml"), []byte(fmt.Sprintf(`[author]
name = "author"
email = "author@example.com"
[challenge.metadata]
name = "%s"
type = "web"
instanced = true
flag = "flag{private}"
points = 100
[challenge.env]
docker_compose = "stack.yml"
default_port_var = "WEB_PORT"
`, name)), 0600))
	check(os.WriteFile(filepath.Join(dir, "stack.yml"), []byte(`services:
  web:
    image: python:3.12-slim-bookworm
    command: ["python","-m","http.server","8081"]
    cap_drop: [ALL]
    security_opt: [no-new-privileges:true]
    mem_limit: 128m
    cpus: 0.25
    pids_limit: 50
    ports: ["${WEB_PORT}:8081", "${API_PORT}:8080"]
`), 0600))
	check(manager.StartDeployPipeline(dir, false, false, false))
	defer manager.KillChallengeInstances(name)
	path = "instances/" + name
	var stack InstanceResponse
	request("POST", path+"/spawn", bob, 200, &stack)
	if len(stack.Port) != 2 || stack.Port[1] != stack.DefaultPort {
		t.Fatalf("wrong Compose host port order: %+v", stack)
	}
	checkService(stack.DefaultPort)
	request("DELETE", path, bob, 200, nil)
}
