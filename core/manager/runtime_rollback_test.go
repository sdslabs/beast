package manager

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/core/cache"
	cfg "github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	"github.com/sdslabs/beastv4/pkg/cr"
	"github.com/sdslabs/beastv4/utils"
)

func TestRuntimeRollbackRetainsPortsUntilDurableRetry(t *testing.T) {
	addr := os.Getenv("BEAST_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("set BEAST_TEST_REDIS_ADDR to run Redis rollback integration test")
	}
	oldCache, oldMutex, oldConfig := cache.Cache, cache.CacheMutex, cfg.Cfg
	cache.Cache = redis.NewClient(&redis.Options{Addr: addr, Username: os.Getenv("BEAST_TEST_REDIS_USER"), Password: os.Getenv("BEAST_TEST_REDIS_PASSWORD")})
	cache.CacheMutex = &sync.RWMutex{}
	defer func() { cache.Cache.Close(); cache.Cache, cache.CacheMutex, cfg.Cfg = oldCache, oldMutex, oldConfig }()
	if err := cache.Cache.Ping(context.Background()).Err(); err != nil {
		t.Fatal(err)
	}
	var allowRemoval, allowStart atomic.Bool
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/_ping"):
			w.Header().Set("API-Version", "1.41")
			fmt.Fprint(w, "OK")
		case strings.HasSuffix(r.URL.Path, "/containers/create"):
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"Id":"rollback-container"}`)
		case strings.HasSuffix(r.URL.Path, "/start") && allowStart.Load():
			w.WriteHeader(http.StatusNoContent)
		case allowRemoval.Load():
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"message":"daemon cleanup unavailable"}`)
		}
	}))
	defer daemon.Close()
	t.Setenv("DOCKER_HOST", daemon.URL)
	t.Setenv("DOCKER_API_VERSION", "1.41")
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CERT_PATH", "")
	for _, scenario := range []struct {
		instanceID           string
		publicationFailure   bool
		publicationCommitted bool
	}{{"", false, false}, {"player-runtime", false, false}, {"player-publication", true, false}, {"player-lost-publication", true, true}} {
		t.Run("instance-"+scenario.instanceID, func(t *testing.T) {
			instanceID := scenario.instanceID
			allowRemoval.Store(false)
			allowStart.Store(scenario.publicationFailure)
			host := fmt.Sprintf("rollback-test-%d", time.Now().UnixNano())
			cfg.Cfg = &cfg.BeastConfig{AvailableServers: map[string]cfg.AvailableServer{host: {Host: "127.0.0.1", Active: true, PortRange: "31000:31001"}}}
			defer cache.Cache.Del(context.Background(), utils.HostToKey(host), utils.ContainerToKey(host, "rollback-container"))
			config := &cfg.BeastChallengeConfig{}
			config.Resources.CPUShares = 1024
			config.Resources.CPUsLimit = 1
			config.Resources.Memory = 1 << 30
			config.Resources.PidsLimit = 256
			config.Challenge.Env.Ports = []uint32{80}
			config.Challenge.Env.DefaultPort = 80
			runtime, err := startRuntime(&database.Challenge{Name: "rollback-test", ServerDeployed: host, ImageId: "image"}, config, instanceID)
			if scenario.publicationFailure {
				if err != nil || runtime == nil {
					t.Fatalf("start: runtime=%+v err=%v", runtime, err)
				}
				reservation, err := cache.ReserveSpawn(instanceID)
				if err != nil {
					t.Fatal(err)
				}
				defer reservation.Release()
				if scenario.publicationCommitted {
					clearMarker, err := cache.MarkInstanceSpawning(instanceID)
					if err != nil {
						t.Fatal(err)
					}
					defer clearMarker()
				}
				published := &cache.Instance{InstanceID: instanceID, UserID: instanceID, ChallengeName: "rollback-test",
					ContainerID: runtime.id, PortOwner: runtime.owner, ServerDeployed: host, DeploymentType: runtime.kind}
				err = reservation.Publish(published, time.Minute)
				if scenario.publicationCommitted {
					if err != nil {
						t.Fatal(err)
					}
					defer cache.DeleteInstance(instanceID)
					// Publication committed, but SpawnInstance received no reply.
					err = errors.New("lost publication reply")
				} else if err == nil {
					t.Fatal("publication without a spawn marker unexpectedly succeeded")
				}
				runtime.cleanupID = uuid.NewString() // publication may have committed
				err = errors.Join(err, runtime.remove())
			} else {
				var cleanupErr *cr.ContainerStartCleanupError
				if !errors.As(err, &cleanupErr) || cleanupErr.ContainerID != "rollback-container" {
					t.Fatalf("missing typed client rollback error: %v", err)
				}
			}
			if err == nil || runtime == nil || runtime.id != "rollback-container" {
				t.Fatalf("runtime=%+v err=%v", runtime, err)
			}
			defer cache.DeleteInstance(runtime.cleanupID)
			if instanceID != "" && !scenario.publicationFailure {
				known, err := cache.IsInstanceKnown(instanceID)
				if err != nil || !known || runtime.cleanupID != instanceID {
					t.Fatalf("retained instance exposed to orphan cleanup: known=%v id=%s err=%v", known, runtime.cleanupID, err)
				}
			}
			saved, err := cache.GetInstance(runtime.cleanupID)
			if err != nil || saved.ContainerID != runtime.id || saved.PortOwnerID() != runtime.owner {
				t.Fatalf("lost cleanup identity: %+v %v", saved, err)
			}
			if ttl := cache.Cache.TTL(context.Background(), utils.InstanceToKey(runtime.cleanupID)).Val(); ttl != -1 {
				t.Fatalf("cleanup metadata has TTL: %v", ttl)
			}
			owned, err := cache.Cache.SMembers(context.Background(), utils.ContainerToKey(host, runtime.owner)).Result()
			if err != nil || len(owned) != 1 || owned[0] != "31000" {
				t.Fatalf("lost port ownership: %v %v", owned, err)
			}
			pending, err := cache.PendingInstanceDeletions()
			if err != nil || !containsCleanupID(pending, runtime.cleanupID) {
				t.Fatalf("cleanup not pending: %v %v", pending, err)
			}
			// Only the second port may be allocated while removal is unconfirmed.
			ports, err := cache.GetFreePortsOnHost(host, 31000, 2, 1)
			if err != nil || len(ports) != 1 || ports[0] != 31001 {
				t.Fatalf("reservation was reused: %v %v", ports, err)
			}
			if err := KillInstance(runtime.cleanupID); err == nil {
				t.Fatal("unconfirmed retry succeeded")
			}
			if _, err := cache.GetInstance(runtime.cleanupID); err != nil {
				t.Fatal("failed retry discarded metadata", err)
			}
			allowRemoval.Store(true)
			// Execute the release, but lose its reply. The original rollback must
			// not reconstruct ownership when it sees this ambiguous error.
			hook := &lostReleaseReply{ownerKey: utils.ContainerToKey(host, runtime.owner)}
			hook.armed.Store(true)
			cache.Cache.AddHook(hook)
			if err := runtime.remove(); err == nil || !strings.Contains(err.Error(), "lost release reply") {
				t.Fatalf("expected ambiguous release: %v", err)
			}
			if n := cache.Cache.SCard(context.Background(), hook.ownerKey).Val(); n != 0 {
				t.Fatalf("rollback reconstructed released ownership: %d", n)
			}
			ports, err = cache.GetFreePortsOnHost(host, 31000, 2, 1)
			if err != nil || len(ports) != 1 || ports[0] != 31000 {
				t.Fatalf("confirmed removal did not free port: %v %v", ports, err)
			}
			if scenario.publicationCommitted {
				// Successful rollback acknowledges only its temporary record.
				if err := runtime.remove(); err != nil {
					t.Fatal(err)
				}
				published, err := cache.GetUserInstance(instanceID, "rollback-test")
				if err != nil || published.InstanceID != instanceID || published.UserID != instanceID {
					t.Fatalf("rollback wiped published lease/metadata: %+v %v", published, err)
				}
			} else if err := KillInstance(runtime.cleanupID); err != nil {
				t.Fatal(err)
			}
			reserved, err := cache.Cache.SIsMember(context.Background(), utils.HostToKey(host), 31000).Result()
			if err != nil || !reserved {
				t.Fatalf("metadata retry freed a reallocated port: reserved=%v err=%v", reserved, err)
			}
			if _, err := cache.GetInstance(runtime.cleanupID); !errors.Is(err, redis.Nil) {
				t.Fatalf("successful retry left metadata: %v", err)
			}
		})
	}
}

func TestRuntimeRollbackWithoutCache(t *testing.T) {
	oldCache, oldConfig := cache.Cache, cfg.Cfg
	cache.Cache = nil
	cfg.Cfg = &cfg.BeastConfig{AvailableServers: map[string]cfg.AvailableServer{
		"local": {Host: "127.0.0.1", Active: true},
	}}
	defer func() { cache.Cache, cfg.Cfg = oldCache, oldConfig }()
	var failRemoval atomic.Bool
	var removals atomic.Int32
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.Header().Set("API-Version", "1.41")
			fmt.Fprint(w, "OK")
			return
		}
		removals.Add(1)
		if failRemoval.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"message":"cleanup unavailable"}`)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer daemon.Close()
	t.Setenv("DOCKER_HOST", daemon.URL)
	t.Setenv("DOCKER_API_VERSION", "1.41")
	t.Setenv("DOCKER_TLS_VERIFY", "")
	t.Setenv("DOCKER_CERT_PATH", "")
	for _, fail := range []bool{false, true} {
		failRemoval.Store(fail)
		for _, ports := range [][]uint32{nil, {31000}} {
			runtime := challengeRuntime{host: "local", id: "actual-id", owner: "actual-id",
				kind: core.DEPLOYMENT_TYPES["standard_docker"], cleanupID: "retry-id", ports: ports}
			if err := runtime.remove(); err == nil || !strings.Contains(err.Error(), "Redis unavailable") {
				t.Fatalf("nil-cache rollback: fail=%v ports=%v err=%v", fail, ports, err)
			}
		}
	}
	if removals.Load() != 0 {
		t.Fatal("rollback stopped runtime before durable cleanup preparation")
	}
	// Published instances already have durable metadata, but still return an
	// error rather than panicking when port release cannot reach Redis.
	failRemoval.Store(false)
	runtime := challengeRuntime{host: "local", id: "published", owner: "published", kind: core.DEPLOYMENT_TYPES["standard_docker"]}
	if err := runtime.remove(); err == nil || !strings.Contains(err.Error(), "Redis unavailable") {
		t.Fatalf("nil-cache published removal: %v", err)
	}
	if err := KillInstance("retry-id"); err == nil {
		t.Fatal("nil-cache KillInstance unexpectedly succeeded")
	}
}

// lostReleaseReply models a completed Redis script whose response was lost.
// Returning the error after next also ensures this is not a pre-execution fault.
type lostReleaseReply struct {
	ownerKey string
	armed    atomic.Bool
}

func (h *lostReleaseReply) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		return next(ctx, network, addr)
	}
}

func (h *lostReleaseReply) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		err := next(ctx, cmd)
		args := cmd.Args()
		if err == nil && cmd.Name() == "eval" && len(args) == 5 && args[4] == h.ownerKey &&
			strings.Contains(fmt.Sprint(args[1]), "SMEMBERS") && h.armed.CompareAndSwap(true, false) {
			return errors.New("lost release reply")
		}
		return err
	}
}

func (h *lostReleaseReply) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func containsCleanupID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}
