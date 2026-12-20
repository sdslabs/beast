package cache

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/sdslabs/beastv4/utils"
)

func setupRedisIntegrationTest(t *testing.T) func() {
	t.Helper()

	addr := os.Getenv("BEAST_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("set BEAST_TEST_REDIS_ADDR to run Redis cache integration tests")
	}

	db := 0
	if rawDB := os.Getenv("BEAST_TEST_REDIS_DB"); rawDB != "" {
		parsed, err := strconv.Atoi(rawDB)
		if err != nil {
			t.Fatalf("invalid BEAST_TEST_REDIS_DB: %v", err)
		}
		db = parsed
	}

	previousCache := Cache
	previousMutex := CacheMutex
	previousConfig := cacheConfig

	CacheMutex = &sync.RWMutex{}
	Cache = redis.NewClient(&redis.Options{
		Addr:     addr,
		Username: os.Getenv("BEAST_TEST_REDIS_USER"),
		Password: os.Getenv("BEAST_TEST_REDIS_PASSWORD"),
		DB:       db,
	})
	cacheConfig.DB = uint32(db)

	ctx := context.Background()
	if err := Cache.Ping(ctx).Err(); err != nil {
		t.Fatalf("ping redis: %v", err)
	}
	if os.Getenv("BEAST_TEST_REDIS_FLUSH") == "1" {
		if err := Cache.FlushDB(ctx).Err(); err != nil {
			t.Fatalf("flush redis db: %v", err)
		}
	}

	return func() {
		_ = Cache.Close()
		Cache = previousCache
		CacheMutex = previousMutex
		cacheConfig = previousConfig
	}
}

func TestConcurrentMultiPortReservationDoesNotOverlap(t *testing.T) {
	cleanup := setupRedisIntegrationTest(t)
	defer cleanup()

	host := fmt.Sprintf("beast-test-host-%d", time.Now().UnixNano())
	defer func() {
		Cache.Del(context.Background(), utils.HostToKey(host))
	}()

	const workers = 40
	const portsPerWorker = 3
	errCh := make(chan error, workers)
	results := make(chan []uint32, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			ports, err := GetFreePortsOnHost(host, 30000, 1000, portsPerWorker)
			if err != nil {
				errCh <- err
				return
			}
			results <- ports
		}()
	}

	close(start)
	wg.Wait()
	close(errCh)
	close(results)

	for err := range errCh {
		t.Fatalf("reserve ports: %v", err)
	}

	seen := map[uint32]bool{}
	for ports := range results {
		if len(ports) != portsPerWorker {
			t.Fatalf("expected %d ports per reservation, got %d", portsPerWorker, len(ports))
		}
		for _, port := range ports {
			if seen[port] {
				t.Fatalf("port %d was allocated more than once", port)
			}
			seen[port] = true
		}
	}

	expected := workers * portsPerWorker
	if len(seen) != expected {
		t.Fatalf("expected %d unique reserved ports, got %d", expected, len(seen))
	}
}

func TestAssignAndFreeContainerPortsOnHost(t *testing.T) {
	cleanup := setupRedisIntegrationTest(t)
	defer cleanup()

	host := fmt.Sprintf("beast-test-free-host-%d", time.Now().UnixNano())
	owner := fmt.Sprintf("beast-test-owner-%d", time.Now().UnixNano())
	defer func() {
		Cache.Del(context.Background(), utils.HostToKey(host), utils.ContainerToKey(host, owner))
	}()

	ports, err := GetFreePortsOnHost(host, 31000, 10, 2)
	if err != nil {
		t.Fatalf("reserve ports: %v", err)
	}
	if err := AssignPortsOnHostToContainer(host, owner, ports); err != nil {
		t.Fatalf("assign ports: %v", err)
	}

	assigned, err := GetContainerPortsOnHost(host, owner)
	if err != nil {
		t.Fatalf("get assigned ports: %v", err)
	}
	if len(assigned) != len(ports) {
		t.Fatalf("expected %d assigned ports, got %d", len(ports), len(assigned))
	}

	if err := FreeContainerPortsOnHost(host, owner); err != nil {
		t.Fatalf("free assigned ports: %v", err)
	}

	assignedAfterFree, err := GetContainerPortsOnHost(host, owner)
	if err != nil {
		t.Fatalf("get assigned ports after free: %v", err)
	}
	if len(assignedAfterFree) != 0 {
		t.Fatalf("expected no assigned ports after free, got %v", assignedAfterFree)
	}

	reallocated, err := GetFreePortsOnHost(host, 31000, 10, 2)
	if err != nil {
		t.Fatalf("reserve ports after free: %v", err)
	}
	for i := range ports {
		if reallocated[i] != ports[i] {
			t.Fatalf("expected freed port %d to be reusable, got %d", ports[i], reallocated[i])
		}
	}
}

func TestInstanceMetadataOutlivesExpiryMarkerAndQueue(t *testing.T) {
	cleanup := setupRedisIntegrationTest(t)
	defer cleanup()
	if os.Getenv("BEAST_TEST_REDIS_FLUSH") != "1" {
		t.Skip("set BEAST_TEST_REDIS_FLUSH=1 for deletion queue tests")
	}

	instanceID := fmt.Sprintf("inst-%d", time.Now().UnixNano())
	instance := &Instance{
		InstanceID:     instanceID,
		ChallengeName:  "durable-instance",
		ContainerID:    "container-" + instanceID,
		PortOwner:      "owner-" + instanceID,
		Port:           []uint32{31337, 31338},
		DefaultPort:    31338,
		UserID:         "user-1",
		Username:       "user-1",
		CreatedAt:      time.Now(),
		ExpiresAt:      time.Now().Add(50 * time.Millisecond),
		DeploymentType: "standard_docker",
		ServerDeployed: "localhost",
	}

	if err := publishTestInstance(instance, 50*time.Millisecond); err != nil {
		t.Fatalf("save instance: %v", err)
	}
	time.Sleep(100 * time.Millisecond)

	if got, err := GetInstance(instanceID); err != nil {
		t.Fatalf("durable instance metadata expired with marker: %v", err)
	} else if len(got.Port) != 2 || got.Port[0] != 31337 || got.Port[1] != got.DefaultPort || got.DefaultPort != 31338 {
		t.Fatalf("lost host port mapping: %+v", got)
	}

	expired, err := GetExpiredInstances()
	if err != nil {
		t.Fatalf("get expired instances: %v", err)
	}
	if len(expired) != 1 || expired[0].InstanceID != instanceID {
		t.Fatalf("expected durable expired instance %s, got %#v", instanceID, expired)
	}

	if err := QueueInstanceForDeletion(instanceID); err != nil {
		t.Fatalf("queue instance for deletion: %v", err)
	}
	if _, err := GetInstance(instanceID); err != nil {
		t.Fatalf("queueing deletion should keep durable metadata readable: %v", err)
	}

	for i := 0; i < 2; i++ {
		queued, err := PendingInstanceDeletions()
		if err != nil || len(queued) != 1 || queued[0] != instanceID {
			t.Fatalf("expected pending instance %s until acknowledged, got %#v: %v", instanceID, queued, err)
		}
	}

	if err := DeleteInstance(instanceID); err != nil {
		t.Fatalf("delete instance metadata: %v", err)
	}
	if n, err := pendingCount(); err != nil || n != 0 {
		t.Fatalf("acknowledgement left pending work: %d, %v", n, err)
	}
	if _, err := GetInstance(instanceID); err == nil {
		t.Fatalf("expected instance metadata to be deleted after successful cleanup")
	}
}

func TestExpiryCannotDeleteReplacementOrReviveOldLease(t *testing.T) {
	defer setupRedisIntegrationTest(t)()
	if os.Getenv("BEAST_TEST_REDIS_FLUSH") != "1" {
		t.Skip("requires isolated deletion queue")
	}
	old := Instance{InstanceID: "old", UserID: "u", ChallengeName: "c", ExpiresAt: time.Now().Add(time.Minute)}
	if err := publishTestInstance(&old, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := ExtendInstance(old.InstanceID, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := QueueInstanceForDeletion(old.InstanceID); err != nil {
		t.Fatal(err)
	}
	if n, err := pendingCount(); err != nil || n != 0 {
		t.Fatalf("queued extended lease: %d, %v", n, err)
	}
	if err := Cache.Del(context.Background(), utils.InstanceExpiryToKey(old.InstanceID), utils.UserChallengeToKey("u", "c")).Err(); err != nil {
		t.Fatal(err)
	}
	next := old
	next.InstanceID = "new"
	if err := publishTestInstance(&next, time.Minute); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := QueueInstanceForDeletion(old.InstanceID); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := pendingCount(); err != nil || n != 1 {
		t.Fatalf("duplicate expiry events: %d, %v", n, err)
	}
	if err := ExtendInstance(old.InstanceID, time.Minute); err == nil {
		t.Fatal("revived expired lease")
	}
	if err := DeleteInstance(old.InstanceID); err != nil {
		t.Fatal(err)
	}
	if got, err := GetUserInstance("u", "c"); err != nil || got.InstanceID != "new" {
		t.Fatalf("replacement mapping lost: %v, %v", got, err)
	}
}

func TestRedisExpiryMarkerSubscription(t *testing.T) {
	cleanup := setupRedisIntegrationTest(t)
	defer cleanup()

	if err := EnableKeyspaceExpiryNotifications(); err != nil {
		t.Skipf("redis keyspace notifications are unavailable: %v", err)
	}

	instanceID := fmt.Sprintf("event-%d", time.Now().UnixNano())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	events := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		if err := SubscribeExpiredInstanceMarkers(ctx, func(expiredInstanceID string) {
			events <- expiredInstanceID
		}); err != nil && ctx.Err() == nil {
			errCh <- err
		}
	}()

	time.Sleep(50 * time.Millisecond)
	if err := Cache.Set(context.Background(), utils.InstanceExpiryToKey(instanceID), instanceID, 50*time.Millisecond).Err(); err != nil {
		t.Fatalf("set expiry marker: %v", err)
	}

	select {
	case got := <-events:
		if got != instanceID {
			t.Fatalf("expected expiry event for %s, got %s", instanceID, got)
		}
	case err := <-errCh:
		t.Fatalf("expiry subscriber failed: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for Redis expiry marker event")
	}
}

func publishTestInstance(instance *Instance, ttl time.Duration) error {
	reservation, err := ReserveSpawn(instance.UserID)
	if err != nil {
		return err
	}
	defer reservation.Release()
	clear, err := MarkInstanceSpawning(instance.InstanceID)
	if err != nil {
		return err
	}
	defer clear()
	return reservation.Publish(instance, ttl)
}

func pendingCount() (int, error) {
	ids, err := PendingInstanceDeletions()
	return len(ids), err
}
