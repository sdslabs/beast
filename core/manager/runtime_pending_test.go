package manager

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/core/cache"
	cfg "github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	"github.com/sdslabs/beastv4/utils"
)

func TestPendingComposeCleanupBlocksStartBeforeAllocation(t *testing.T) {
	addr := os.Getenv("BEAST_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("set BEAST_TEST_REDIS_ADDR to run Redis rollback integration test")
	}
	oldCache, oldMutex, oldConfig := cache.Cache, cache.CacheMutex, cfg.Cfg
	cache.Cache = redis.NewClient(&redis.Options{Addr: addr, Username: os.Getenv("BEAST_TEST_REDIS_USER"), Password: os.Getenv("BEAST_TEST_REDIS_PASSWORD")})
	cache.CacheMutex = &sync.RWMutex{}
	defer func() { cache.Cache.Close(); cache.Cache, cache.CacheMutex, cfg.Cfg = oldCache, oldMutex, oldConfig }()
	ctx := context.Background()
	if err := cache.Cache.Ping(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("pending-compose-%d", time.Now().UnixNano())
	host := name + "-host"
	cfg.Cfg = &cfg.BeastConfig{AvailableServers: map[string]cfg.AvailableServer{
		host: {Host: "127.0.0.1", Active: true, PortRange: "31000:31001"},
	}}
	defer cache.Cache.Del(ctx, utils.HostToKey(host), utils.ContainerToKey(host, utils.ProjectNameNotInstanced(name)))
	pending := challengeRuntime{host: host, challenge: name, cleanupID: name + "-cleanup",
		id: "old-container", owner: utils.ProjectNameNotInstanced(name), kind: core.DEPLOYMENT_TYPES["docker_compose"], ports: []uint32{31000}}
	if err := pending.retainForCleanup(); err != nil {
		t.Fatal(err)
	}
	defer cache.DeleteInstance(pending.cleanupID)
	config := &cfg.BeastChallengeConfig{}
	config.Challenge.Env.DockerCompose = "docker-compose.yml"
	config.Challenge.Env.PortVariables = []string{"PORT"}
	config.Challenge.Env.DefaultPortVar = "PORT"
	challenge := &database.Challenge{Name: name, ServerDeployed: host}
	lock := lifecycleLock(name)
	lock.Lock()
	runtime, err := startRuntime(challenge, config, "")
	lock.Unlock()
	if runtime != nil || err == nil || !strings.Contains(err.Error(), "pending runtime cleanup") {
		t.Fatalf("pending shared Compose start: runtime=%+v err=%v", runtime, err)
	}
	if n := cache.Cache.SCard(ctx, utils.HostToKey(host)).Val(); n != 0 {
		t.Fatalf("blocked start allocated ports: %d", n)
	}
}

func TestRuntimeStartWithoutCache(t *testing.T) {
	oldCache := cache.Cache
	cache.Cache = nil
	defer func() { cache.Cache = oldCache }()
	if _, err := startRuntime(&database.Challenge{Name: "no-cache"}, &cfg.BeastChallengeConfig{}, ""); err == nil {
		t.Fatal("nil-cache start unexpectedly succeeded")
	}
}
