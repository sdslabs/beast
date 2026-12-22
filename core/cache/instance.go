package cache

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/redis/go-redis/v9"
	"github.com/sdslabs/beastv4/utils"
	"slices"
	"time"

	log "github.com/sirupsen/logrus"
)

type Instance struct {
	InstanceID     string    `json:"instance_id"`
	ChallengeName  string    `json:"challenge_name"`
	ContainerID    string    `json:"container_id"`
	PortOwner      string    `json:"port_owner"`
	Port           []uint32  `json:"port"`
	DefaultPort    uint32    `json:"default_port"`
	UserID         string    `json:"user_id"`
	Username       string    `json:"username"`
	CreatedAt      time.Time `json:"created_at"`
	ExpiresAt      time.Time `json:"expires_at"`
	DeploymentType string    `json:"deployment_type"`
	ServerDeployed string    `json:"server_deployed"`
}

// UnmarshalJSON accepts the scalar port persisted before multi-port instances.
// Keep the stored order: the first port is the stable legacy default.
func (instance *Instance) UnmarshalJSON(data []byte) error {
	type plainInstance Instance
	var decoded plainInstance
	wire := struct {
		*plainInstance
		Port json.RawMessage `json:"port"`
	}{plainInstance: &decoded}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	if len(wire.Port) > 0 {
		if err := json.Unmarshal(wire.Port, &decoded.Port); err != nil {
			var port uint32
			if err := json.Unmarshal(wire.Port, &port); err != nil {
				return fmt.Errorf("invalid instance port: %w", err)
			}
			decoded.Port = []uint32{port}
		}
	}
	if decoded.DefaultPort == 0 && len(decoded.Port) > 0 {
		decoded.DefaultPort = decoded.Port[0]
	}
	*instance = Instance(decoded)
	return nil
}

func (instance *Instance) PortOwnerID() string {
	if instance.PortOwner != "" {
		return instance.PortOwner
	}

	return instance.ContainerID
}

// IsInstanceKnown checks both keys in one Redis command so publishing metadata
// and dropping the temporary marker cannot expose a gap to orphan cleanup.
func IsInstanceKnown(id string) (bool, error) {
	if Cache == nil {
		return false, fmt.Errorf("redis cache not initialized")
	}
	n, err := Cache.Exists(context.Background(), utils.InstanceToKey(id), utils.InstanceSpawningToKey(id)).Result()
	return n > 0, err
}

func MarkInstanceSpawning(id string) (func(), error) {
	key := utils.InstanceSpawningToKey(id)
	client := Cache
	if client == nil {
		return nil, fmt.Errorf("redis cache not initialized")
	}
	if err := client.Set(context.Background(), key, id, 10*time.Minute).Err(); err != nil {
		return nil, err
	}
	return func() {
		if err := client.Del(context.Background(), key).Err(); err != nil {
			log.Warnf("clear spawn marker for %s: %v", id, err)
		}
	}, nil
}

func GetInstance(instanceID string) (*Instance, error) {
	if Cache == nil {
		return nil, fmt.Errorf("redis cache not initialized")
	}

	ctx := context.Background()
	CacheMutex.RLock()
	defer CacheMutex.RUnlock()

	key := utils.InstanceToKey(instanceID)
	data, err := Cache.Get(ctx, key).Bytes()
	if err != nil {
		return nil, fmt.Errorf("instance not found: %w", err)
	}

	var instance Instance
	err = json.Unmarshal(data, &instance)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal instance: %w", err)
	}

	return &instance, nil
}

func GetUserInstance(userID, challengeName string) (*Instance, error) {
	if Cache == nil {
		return nil, fmt.Errorf("redis cache not initialized")
	}
	return instanceForMapping(context.Background(), utils.UserChallengeToKey(userID, challengeName))
}

func instanceForMapping(ctx context.Context, key string) (*Instance, error) {
	id, err := Cache.Get(ctx, key).Result()
	if err != nil {
		return nil, fmt.Errorf("user instance not found: %w", err)
	}
	return GetInstance(id)
}

func GetUserInstances(userID string) ([]*Instance, error) {
	if Cache == nil {
		return nil, fmt.Errorf("redis cache not initialized")
	}
	ctx := context.Background()
	var instances []*Instance
	iter := Cache.Scan(ctx, 0, utils.UserChallengesAllKey(userID), 0).Iterator()
	for iter.Next(ctx) {
		instance, err := instanceForMapping(ctx, iter.Val())
		if errors.Is(err, redis.Nil) {
			continue // lease expired during the scan
		}
		if err != nil {
			return nil, err
		}
		instances = append(instances, instance)
	}
	return instances, iter.Err()
}

func GetAllInstances() ([]*Instance, error) {
	if Cache == nil {
		return nil, fmt.Errorf("redis cache not initialized")
	}
	ids, err := Cache.SMembers(context.Background(), utils.InstancesSetKey).Result()
	if err != nil {
		return nil, fmt.Errorf("failed to get instance IDs: %w", err)
	}
	instances := make([]*Instance, 0, len(ids))
	for _, id := range ids {
		instance, err := GetInstance(id)
		if errors.Is(err, redis.Nil) {
			continue // concurrently deleted
		}
		if err != nil {
			return nil, err
		}
		instances = append(instances, instance)
	}
	return instances, nil
}

func GetChallengeInstances(challengeName string) ([]*Instance, error) {
	instances, err := GetAllInstances()
	return slices.DeleteFunc(instances, func(i *Instance) bool {
		return i.ChallengeName != challengeName
	}), err
}

func DeleteInstance(instanceID string) error {
	if Cache == nil {
		return fmt.Errorf("redis cache not initialized")
	}

	ctx := context.Background()
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	if err := migrateInstanceDeletionQueue(ctx); err != nil {
		return err
	}
	key := utils.InstanceToKey(instanceID)
	data, err := Cache.Get(ctx, key).Bytes()
	if err != nil {
		return fmt.Errorf("instance not found: %w", err)
	}

	var instance Instance
	err = json.Unmarshal(data, &instance)
	if err != nil {
		return fmt.Errorf("failed to unmarshal instance: %w", err)
	}

	userKey := utils.UserChallengeToKey(instance.UserID, instance.ChallengeName)
	expiryKey := utils.InstanceExpiryToKey(instanceID)
	if err := Cache.Eval(ctx, `
		-- Redis script errors do not roll back preceding writes. Read/type-check
		-- every key before unlinking anything, and compare the metadata snapshot.
		local owner = redis.call("GET", KEYS[2])
		redis.call("SISMEMBER", KEYS[4], ARGV[1])
		redis.call("SISMEMBER", KEYS[5], ARGV[1])
		if redis.call("GET", KEYS[1]) ~= ARGV[2] then
			return redis.error_reply("instance metadata changed")
		end
		if owner == ARGV[1] then redis.call("DEL", KEYS[2]) end
		redis.call("DEL", KEYS[1], KEYS[3])
		redis.call("SREM", KEYS[4], ARGV[1])
		redis.call("SREM", KEYS[5], ARGV[1])
		return 1`, []string{key, userKey, expiryKey, utils.InstancesSetKey, utils.InstanceDeletionQueue}, instanceID, data).Err(); err != nil {
		return fmt.Errorf("delete instance metadata: %w", err)
	}

	log.Debugf("Deleted instance %s for user %s, challenge %s",
		instanceID, instance.UserID, instance.ChallengeName)

	return nil
}

func ExtendInstance(instanceID string, additionalTime time.Duration) error {
	if Cache == nil {
		return fmt.Errorf("redis cache not initialized")
	}

	ctx := context.Background()
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	key := utils.InstanceToKey(instanceID)

	data, err := Cache.Get(ctx, key).Bytes()
	if err != nil {
		return fmt.Errorf("instance not found: %w", err)
	}

	var instance Instance
	err = json.Unmarshal(data, &instance)
	if err != nil {
		return fmt.Errorf("failed to unmarshal instance: %w", err)
	}

	newExpiresAt := instance.ExpiresAt.Add(additionalTime)
	instance.ExpiresAt = newExpiresAt

	newTTL := time.Until(newExpiresAt)
	if newTTL <= 0 {
		return fmt.Errorf("instance has already expired")
	}

	updatedData, err := json.Marshal(instance)
	if err != nil {
		return fmt.Errorf("failed to marshal instance: %w", err)
	}

	userKey := utils.UserChallengeToKey(instance.UserID, instance.ChallengeName)
	expiryKey := utils.InstanceExpiryToKey(instanceID)
	updated, err := Cache.Eval(ctx, `
		if redis.call("GET", KEYS[2]) ~= ARGV[1] or redis.call("GET", KEYS[3]) ~= ARGV[1]
			or redis.call("GET", KEYS[1]) ~= ARGV[2] then return 0 end
		redis.call("SET", KEYS[1], ARGV[3])
		redis.call("PEXPIRE", KEYS[2], ARGV[4])
		redis.call("PEXPIRE", KEYS[3], ARGV[4])
		return 1`, []string{key, userKey, expiryKey}, instanceID, data, updatedData, newTTL.Milliseconds()).Int()
	if err != nil {
		return fmt.Errorf("extend instance metadata: %w", err)
	}
	if updated == 0 {
		return fmt.Errorf("instance lease expired or changed")
	}

	log.Debugf("Extended instance %s by %v, new expiration: %v", instanceID, additionalTime, newExpiresAt)

	return nil
}

func CountUserInstances(userID string) (int, error) {
	if Cache == nil {
		return 0, fmt.Errorf("redis cache not initialized")
	}

	ctx := context.Background()
	CacheMutex.RLock()
	defer CacheMutex.RUnlock()

	pattern := utils.UserChallengesAllKey(userID)
	count := 0

	iter := Cache.Scan(ctx, 0, pattern, 0).Iterator()
	for iter.Next(ctx) {
		count++
	}

	return count, iter.Err()
}

func QueueInstanceForDeletion(instanceID string) error {
	if Cache == nil {
		return fmt.Errorf("redis cache not initialized")
	}

	ctx := context.Background()
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	if err := migrateInstanceDeletionQueue(ctx); err != nil {
		return err
	}
	key := utils.InstanceToKey(instanceID)

	data, err := Cache.Get(ctx, key).Bytes()
	if err != nil {
		return fmt.Errorf("instance not found: %w", err)
	}

	var instance Instance
	err = json.Unmarshal(data, &instance)
	if err != nil {
		return fmt.Errorf("failed to unmarshal instance: %w", err)
	}

	userKey := utils.UserChallengeToKey(instance.UserID, instance.ChallengeName)
	expiryKey := utils.InstanceExpiryToKey(instanceID)
	// The event can arrive after an extension or after a replacement has spawned.
	queued, err := Cache.Eval(ctx, `
		if redis.call("EXISTS", KEYS[3]) == 1 or redis.call("GET", KEYS[1]) ~= ARGV[2]
			or redis.call("SISMEMBER", KEYS[4], ARGV[1]) == 0 then return 0 end
		local owner = redis.call("GET", KEYS[2])
		redis.call("SADD", KEYS[5], ARGV[1])
		redis.call("SREM", KEYS[4], ARGV[1])
		if owner == ARGV[1] then redis.call("DEL", KEYS[2]) end
		return 1`, []string{key, userKey, expiryKey, utils.InstancesSetKey, utils.InstanceDeletionQueue}, instanceID, data).Int()
	if err != nil {
		return fmt.Errorf("failed to queue instance for deletion: %w", err)
	}
	if queued == 0 {
		return nil
	}

	log.Debugf("Queued instance %s for deletion (user: %s, challenge: %s)",
		instanceID, instance.UserID, instance.ChallengeName)

	return nil
}

// PendingInstanceDeletions leaves work in Redis until the runtime and ports
// are both cleaned up. A failed read or controller restart needs no requeue.
func PendingInstanceDeletions() ([]string, error) {
	if Cache == nil {
		return nil, fmt.Errorf("redis cache not initialized")
	}

	ctx := context.Background()
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	if err := migrateInstanceDeletionQueue(ctx); err != nil {
		return nil, err
	}
	return Cache.SMembers(ctx, utils.InstanceDeletionQueue).Result()
}

// migrateInstanceDeletionQueue restores the original serialized metadata before
// replacing the legacy list with IDs. The compare-and-swap script validates all
// reads before its first write: Lua errors do not roll back Redis mutations.
// Conflicting metadata or malformed payloads leave the entire list untouched for
// operator reconciliation, rather than discarding ownership or pending work.
// Legacy upgrades require LRANGE in the service ACL, in addition to the existing
// list/set/script grants. Already migrated queues need no new commands.
func migrateInstanceDeletionQueue(ctx context.Context) error {
	for {
		payloads, err := Cache.Eval(ctx, `
			local length = redis.pcall("LLEN", KEYS[1])
			-- Sets are already migrated. Other wrong types are rejected by the
			-- caller's set operation before it writes any metadata.
			if type(length) == "table" or length == 0 then return {} end
			return redis.call("LRANGE", KEYS[1], 0, -1)`,
			[]string{utils.InstanceDeletionQueue}).StringSlice()
		if err != nil {
			return fmt.Errorf("read legacy instance deletion queue: %w", err)
		}
		if len(payloads) == 0 {
			return nil
		}
		keys := []string{utils.InstanceDeletionQueue, utils.InstancesSetKey}
		args := make([]any, 0, 2*len(payloads))
		seen := make(map[string]string)
		for _, payload := range payloads {
			var instance Instance
			if err := json.Unmarshal([]byte(payload), &instance); err != nil {
				return fmt.Errorf("decode legacy instance deletion: %w", err)
			}
			if instance.InstanceID == "" {
				return fmt.Errorf("legacy instance deletion has no instance ID")
			}
			if previous, ok := seen[instance.InstanceID]; ok && previous != payload {
				return fmt.Errorf("conflicting legacy deletion payloads for %s", instance.InstanceID)
			}
			seen[instance.InstanceID] = payload
			keys = append(keys, utils.InstanceToKey(instance.InstanceID))
			args = append(args, payload, instance.InstanceID)
		}
		migrated, err := Cache.Eval(ctx, `
			local length = redis.pcall("LLEN", KEYS[1])
			if type(length) == "table" or length ~= #KEYS - 2 then return 0 end
			local entries = redis.call("LRANGE", KEYS[1], 0, -1)
			if #entries ~= #KEYS - 2 then return 0 end
			for i, payload in ipairs(entries) do
				if payload ~= ARGV[2*i-1] then return 0 end
				local metadata = redis.call("GET", KEYS[i+2])
				if metadata and metadata ~= payload then
					return redis.error_reply("conflicting legacy instance metadata")
				end
				redis.call("SISMEMBER", KEYS[2], ARGV[2*i])
			end
			-- No fallible reads/type checks follow the first write. Preserve the
			-- full payload (including unknown fields), not a re-encoded Instance.
			for i, payload in ipairs(entries) do
				redis.call("SET", KEYS[i+2], payload)
				redis.call("SREM", KEYS[2], ARGV[2*i])
			end
			redis.call("DEL", KEYS[1])
			for i = 1, #entries do
				redis.call("SADD", KEYS[1], ARGV[2*i])
			end
			return 1`, keys, args...).Int()
		if err != nil {
			return fmt.Errorf("migrate legacy instance deletion queue: %w", err)
		}
		if migrated == 1 {
			return nil
		}
		// Another controller changed the snapshot; retry without losing work.
	}
}

func GetExpiredInstances() ([]*Instance, error) {
	instances, err := GetAllInstances()
	now := time.Now()
	return slices.DeleteFunc(instances, func(i *Instance) bool {
		return i.ExpiresAt.After(now)
	}), err
}
