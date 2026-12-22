package cache

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/sdslabs/beastv4/utils"
)

func TestInstanceUnmarshalLegacyPorts(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		ports        []uint32
		defaultPort  uint32
	}{
		{"scalar", `"port":31337`, []uint32{31337}, 31337},
		{"scalar explicit default", `"port":31337,"default_port":31338`, []uint32{31337}, 31338},
		{"array fallback preserves order", `"port":[31338,31337]`, []uint32{31338, 31337}, 31338},
		{"array explicit default", `"port":[31338,31337],"default_port":31337`, []uint32{31338, 31337}, 31337},
		{"zero default", `"port":[31338,31337],"default_port":0`, []uint32{31338, 31337}, 31338},
		{"null", `"port":null`, nil, 0},
		{"empty", `"port":[]`, []uint32{}, 0},
		{"missing", `"username":"player"`, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got Instance
			data := `{"instance_id":"old","container_id":"runtime","user_id":"user","challenge_name":"challenge","server_deployed":"worker","created_at":"2025-01-01T00:00:00Z",` + tc.fields + `}`
			if err := json.Unmarshal([]byte(data), &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Port, tc.ports) || got.DefaultPort != tc.defaultPort {
				t.Fatalf("ports/default = %v/%d, want %v/%d", got.Port, got.DefaultPort, tc.ports, tc.defaultPort)
			}
			if got.InstanceID != "old" || got.UserID != "user" || got.ServerDeployed != "worker" || got.PortOwnerID() != "runtime" || got.CreatedAt.Year() != 2025 {
				t.Fatalf("lost metadata: %+v", got)
			}
			encoded, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			var roundTrip Instance
			if err := json.Unmarshal(encoded, &roundTrip); err != nil || !reflect.DeepEqual(roundTrip, got) {
				t.Fatalf("round trip: %+v, %v", roundTrip, err)
			}
		})
	}
	for _, port := range []string{`-1`, `4294967296`, `1.5`, `"31337"`, `{}`, `[1,-1]`} {
		var got Instance
		if err := json.Unmarshal([]byte(`{"port":`+port+`}`), &got); err == nil {
			t.Fatalf("accepted invalid port %s", port)
		}
	}
}

// Global queue keys require a dedicated, idle test database. Unlike the older
// integration tests, these tests do not require FLUSHDB or remove unrelated IDs.
func setupInstanceCompatibilityTest(t *testing.T) {
	t.Helper()
	cleanup := setupRedisIntegrationTest(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	if n, err := Cache.Exists(ctx, utils.InstanceDeletionQueue, utils.InstancesSetKey).Result(); err != nil {
		t.Fatal(err)
	} else if n != 0 {
		t.Skip("requires empty instance queue/index in an isolated Redis test database")
	}
	t.Cleanup(func() { Cache.Del(ctx, utils.InstanceDeletionQueue, utils.InstancesSetKey) })
}

func compatibilityInstance(t *testing.T, suffix string) Instance {
	t.Helper()
	id := fmt.Sprintf("compat-%d-%s", time.Now().UnixNano(), suffix)
	instance := Instance{InstanceID: id, UserID: id, ChallengeName: "legacy", ContainerID: "container-" + id,
		PortOwner: "owner-" + id, Port: []uint32{31337}, DefaultPort: 31337,
		DeploymentType: "docker_compose", ServerDeployed: "worker", ExpiresAt: time.Now().Add(-time.Minute)}
	t.Cleanup(func() {
		Cache.Del(context.Background(), utils.InstanceToKey(id), utils.InstanceExpiryToKey(id), utils.UserChallengeToKey(instance.UserID, instance.ChallengeName))
	})
	return instance
}

func legacyPayload(t *testing.T, instance Instance) string {
	t.Helper()
	data, err := json.Marshal(instance)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	fields["port"] = 31337
	delete(fields, "default_port")
	fields["legacy_metadata"] = map[string]any{"must_survive": true}
	data, err = json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRedisLegacyDeletionMigrationMixedQueue(t *testing.T) {
	setupInstanceCompatibilityTest(t)
	ctx := context.Background()
	old := compatibilityInstance(t, "old")
	other := compatibilityInstance(t, "other")
	fresh := compatibilityInstance(t, "fresh")
	payload := legacyPayload(t, old)
	otherPayload := legacyPayload(t, other)
	// One old record has no metadata; another has expiring metadata. The list
	// includes a duplicate notification and must migrate to just two IDs.
	if err := Cache.RPush(ctx, utils.InstanceDeletionQueue, payload, otherPayload, payload).Err(); err != nil {
		t.Fatal(err)
	}
	if err := Cache.Set(ctx, utils.InstanceToKey(other.InstanceID), otherPayload, time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	if err := Cache.Set(ctx, utils.UserChallengeToKey(old.UserID, old.ChallengeName), "replacement", time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(fresh)
	if err := Cache.Set(ctx, utils.InstanceToKey(fresh.InstanceID), data, 0).Err(); err != nil {
		t.Fatal(err)
	}
	if err := Cache.SAdd(ctx, utils.InstancesSetKey, fresh.InstanceID).Err(); err != nil {
		t.Fatal(err)
	}
	// Enqueue is itself an upgrade entry point, before any pending-work read.
	if err := QueueInstanceForDeletion(fresh.InstanceID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		ids, err := PendingInstanceDeletions()
		if err != nil || len(ids) != 3 || !slices.Contains(ids, old.InstanceID) || !slices.Contains(ids, other.InstanceID) || !slices.Contains(ids, fresh.InstanceID) {
			t.Fatalf("mixed pending IDs: %v, %v", ids, err)
		}
		if raw, err := Cache.Get(ctx, utils.InstanceToKey(old.InstanceID)).Result(); err != nil || raw != payload {
			t.Fatalf("legacy payload not preserved: %q, %v", raw, err)
		}
		if ttl, err := Cache.PTTL(ctx, utils.InstanceToKey(other.InstanceID)).Result(); err != nil || ttl >= 0 {
			t.Fatalf("pending metadata still expires: %v, %v", ttl, err)
		}
	}
	got, err := GetInstance(old.InstanceID)
	if err != nil || got.PortOwnerID() != old.PortOwner || got.ServerDeployed != old.ServerDeployed || got.DefaultPort != 31337 {
		t.Fatalf("legacy cleanup metadata: %+v, %v", got, err)
	}
	for _, instance := range []Instance{old, other, fresh} {
		if err := DeleteInstance(instance.InstanceID); err != nil {
			t.Fatal(err)
		}
	}
	if ids, err := PendingInstanceDeletions(); err != nil || len(ids) != 0 {
		t.Fatalf("acknowledged work remains: %v, %v", ids, err)
	}
	if owner, err := Cache.Get(ctx, utils.UserChallengeToKey(old.UserID, old.ChallengeName)).Result(); err != nil || owner != "replacement" {
		t.Fatalf("replacement lease changed: %q, %v", owner, err)
	}
}

func TestRedisLegacyScalarReadsAndConcurrentMigration(t *testing.T) {
	setupInstanceCompatibilityTest(t)
	ctx := context.Background()
	old := compatibilityInstance(t, "scalar")
	payload := legacyPayload(t, old)
	if err := Cache.Set(ctx, utils.InstanceToKey(old.InstanceID), payload, 0).Err(); err != nil {
		t.Fatal(err)
	}
	if err := Cache.SAdd(ctx, utils.InstancesSetKey, old.InstanceID).Err(); err != nil {
		t.Fatal(err)
	}
	if instances, err := GetExpiredInstances(); err != nil || len(instances) != 1 || instances[0].DefaultPort != 31337 {
		t.Fatalf("expired scalar scan: %v, %v", instances, err)
	}
	if err := Cache.Set(ctx, utils.UserChallengeToKey(old.UserID, old.ChallengeName), old.InstanceID, time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	if got, err := GetUserInstance(old.UserID, old.ChallengeName); err != nil || got.PortOwnerID() != old.PortOwner {
		t.Fatalf("scalar mapping read: %+v, %v", got, err)
	}
	if err := Cache.RPush(ctx, utils.InstanceDeletionQueue, payload).Err(); err != nil {
		t.Fatal(err)
	}
	// Call the helper directly to model independent controllers, without the
	// process-local CacheMutex serializing the migration snapshots.
	var wg sync.WaitGroup
	errors := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errors <- migrateInstanceDeletionQueue(ctx)
		}()
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	if ids, err := PendingInstanceDeletions(); err != nil || len(ids) != 1 || ids[0] != old.InstanceID {
		t.Fatalf("concurrent migration: %v, %v", ids, err)
	}
	if n, err := Cache.SCard(ctx, utils.InstancesSetKey).Result(); err != nil || n != 0 {
		t.Fatalf("pending legacy record remains active: %d, %v", n, err)
	}
}

func TestRedisLegacyMigrationFailsWithoutPartialWrites(t *testing.T) {
	for _, failure := range []string{"malformed", "conflict", "wrong metadata type", "wrong index type"} {
		t.Run(failure, func(t *testing.T) {
			setupInstanceCompatibilityTest(t)
			ctx := context.Background()
			first := compatibilityInstance(t, "first")
			second := compatibilityInstance(t, "second")
			payloads := []string{legacyPayload(t, first), legacyPayload(t, second)}
			switch failure {
			case "malformed":
				payloads[1] = `{"instance_id":`
			case "conflict":
				if err := Cache.Set(ctx, utils.InstanceToKey(second.InstanceID), `{"instance_id":"different"}`, 0).Err(); err != nil {
					t.Fatal(err)
				}
			case "wrong metadata type":
				if err := Cache.SAdd(ctx, utils.InstanceToKey(second.InstanceID), "unexpected").Err(); err != nil {
					t.Fatal(err)
				}
			case "wrong index type":
				if err := Cache.Set(ctx, utils.InstancesSetKey, "unexpected", 0).Err(); err != nil {
					t.Fatal(err)
				}
			}
			if err := Cache.RPush(ctx, utils.InstanceDeletionQueue, payloads[0], payloads[1]).Err(); err != nil {
				t.Fatal(err)
			}
			if _, err := PendingInstanceDeletions(); err == nil {
				t.Fatal("expected migration error")
			}
			if got, err := Cache.LRange(ctx, utils.InstanceDeletionQueue, 0, -1).Result(); err != nil || !reflect.DeepEqual(got, payloads) {
				t.Fatalf("legacy queue changed on error: %v, %v", got, err)
			}
			if n, err := Cache.Exists(ctx, utils.InstanceToKey(first.InstanceID)).Result(); err != nil || n != 0 {
				t.Fatalf("partial metadata write: %d, %v", n, err)
			}
		})
	}
}

func TestRedisDeleteLegacyQueueAndWrongTypeSafety(t *testing.T) {
	setupInstanceCompatibilityTest(t)
	ctx := context.Background()
	old := compatibilityInstance(t, "delete")
	payload := legacyPayload(t, old)
	if err := Cache.RPush(ctx, utils.InstanceDeletionQueue, payload).Err(); err != nil {
		t.Fatal(err)
	}
	// Delete must migrate before trying to read missing legacy metadata.
	if err := DeleteInstance(old.InstanceID); err != nil {
		t.Fatal(err)
	}
	if ids, err := PendingInstanceDeletions(); err != nil || len(ids) != 0 {
		t.Fatalf("delete did not acknowledge legacy payload: %v, %v", ids, err)
	}
	if err := Cache.Set(ctx, utils.InstanceToKey(old.InstanceID), payload, 0).Err(); err != nil {
		t.Fatal(err)
	}
	mapping := utils.UserChallengeToKey(old.UserID, old.ChallengeName)
	if err := Cache.Set(ctx, mapping, old.InstanceID, time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	if err := Cache.Set(ctx, utils.InstancesSetKey, "wrong type", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if err := DeleteInstance(old.InstanceID); err == nil {
		t.Fatal("expected index type error")
	}
	if got, err := Cache.Get(ctx, mapping).Result(); err != nil || got != old.InstanceID {
		t.Fatalf("delete partially removed lease: %q, %v", got, err)
	}
	if got, err := Cache.Get(ctx, utils.InstanceToKey(old.InstanceID)).Result(); err != nil || got != payload {
		t.Fatalf("delete partially removed metadata: %q, %v", got, err)
	}
	if err := Cache.Del(ctx, utils.InstancesSetKey).Err(); err != nil {
		t.Fatal(err)
	}
	if err := Cache.Set(ctx, utils.InstanceDeletionQueue, "wrong type", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if err := DeleteInstance(old.InstanceID); err == nil {
		t.Fatal("expected queue type error")
	}
	if got, err := Cache.Get(ctx, mapping).Result(); err != nil || got != old.InstanceID {
		t.Fatalf("queue type error partially removed lease: %q, %v", got, err)
	}
	if err := Cache.Del(ctx, utils.InstanceDeletionQueue, mapping).Err(); err != nil {
		t.Fatal(err)
	}
	if err := Cache.SAdd(ctx, utils.InstancesSetKey, old.InstanceID).Err(); err != nil {
		t.Fatal(err)
	}
	if err := Cache.SAdd(ctx, mapping, "wrong type").Err(); err != nil {
		t.Fatal(err)
	}
	if err := QueueInstanceForDeletion(old.InstanceID); err == nil {
		t.Fatal("expected mapping type error")
	}
	if n, err := Cache.SCard(ctx, utils.InstanceDeletionQueue).Result(); err != nil || n != 0 {
		t.Fatalf("queue wrote before mapping type error: %d, %v", n, err)
	}
	if active, err := Cache.SIsMember(ctx, utils.InstancesSetKey, old.InstanceID).Result(); err != nil || !active {
		t.Fatalf("queue removed active membership before type error: %v, %v", active, err)
	}
}
