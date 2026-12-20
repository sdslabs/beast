package cache

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/sdslabs/beastv4/utils"

	log "github.com/sirupsen/logrus"
)

type Instance struct {
	InstanceID     string    `json:"instance_id"`
	ChallengeName  string    `json:"challenge_name"`
	ContainerID    string    `json:"container_id"`
	PortOwner      string    `json:"port_owner"`
	CheckHash      string    `json:"check_hash"`
	CheckManifest  string    `json:"check_manifest"`
	Port           []uint32  `json:"port"`
	UserID         string    `json:"user_id"`
	Username       string    `json:"username"`
	CreatedAt      time.Time `json:"created_at"`
	ExpiresAt      time.Time `json:"expires_at"`
	DeploymentType string    `json:"deployment_type"`
	ServerDeployed string    `json:"server_deployed"`
}

func (instance *Instance) PortOwnerID() string {
	if instance.PortOwner != "" {
		return instance.PortOwner
	}

	return instance.ContainerID
}

const InstanceSpawningTTL = 5 * time.Minute

func MarkInstanceSpawning(instanceID string, ttl time.Duration) error {
	if Cache == nil {
		return fmt.Errorf("redis cache not initialized")
	}
	if ttl <= 0 {
		ttl = InstanceSpawningTTL
	}

	ctx := context.Background()
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	spawningKey := utils.InstanceSpawningToKey(instanceID)
	if err := Cache.Set(ctx, spawningKey, instanceID, ttl).Err(); err != nil {
		return fmt.Errorf("failed to mark instance %s as spawning: %w", instanceID, err)
	}

	return nil
}

func ClearInstanceSpawning(instanceID string) error {
	if Cache == nil {
		return fmt.Errorf("redis cache not initialized")
	}

	ctx := context.Background()
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	spawningKey := utils.InstanceSpawningToKey(instanceID)
	if err := Cache.Del(ctx, spawningKey).Err(); err != nil {
		return fmt.Errorf("failed to clear spawning marker for instance %s: %w", instanceID, err)
	}

	return nil
}

func IsInstanceKnown(instanceID string) (bool, error) {
	if Cache == nil {
		return false, fmt.Errorf("redis cache not initialized")
	}

	ctx := context.Background()
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	count, err := Cache.Exists(
		ctx,
		utils.InstanceToKey(instanceID),
		utils.InstanceSpawningToKey(instanceID),
	).Result()
	if err != nil {
		return false, fmt.Errorf("failed to check instance status: %w", err)
	}

	return count > 0, nil
}

func SaveInstance(instance *Instance, ttl time.Duration) error {
	if Cache == nil {
		return fmt.Errorf("redis cache not initialized")
	}

	ctx := context.Background()
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	data, err := json.Marshal(instance)
	if err != nil {
		return fmt.Errorf("failed to marshal instance: %w", err)
	}

	key := utils.InstanceToKey(instance.InstanceID)
	expiryKey := utils.InstanceExpiryToKey(instance.InstanceID)
	userKey := utils.UserChallengeToKey(instance.UserID, instance.ChallengeName)
	pipe := Cache.TxPipeline()
	pipe.Set(ctx, key, data, 0)
	pipe.Set(ctx, expiryKey, instance.InstanceID, ttl)
	pipe.Set(ctx, userKey, instance.InstanceID, ttl)
	pipe.SAdd(ctx, utils.InstancesSetKey, instance.InstanceID)
	pipe.Del(ctx, utils.InstanceSpawningToKey(instance.InstanceID))
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("save instance metadata: %w", err)
	}

	log.Debugf("Saved instance %s for user %s, challenge %s, port %d, expires in %v",
		instance.InstanceID, instance.UserID, instance.ChallengeName, instance.Port, ttl)

	return nil
}

func GetInstance(instanceID string) (*Instance, error) {
	if Cache == nil {
		return nil, fmt.Errorf("redis cache not initialized")
	}

	ctx := context.Background()
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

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

	ctx := context.Background()
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	userKey := utils.UserChallengeToKey(userID, challengeName)
	instanceID, err := Cache.Get(ctx, userKey).Result()
	if err != nil {
		return nil, fmt.Errorf("user instance not found: %w", err)
	}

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

func GetUserInstances(userID string) ([]*Instance, error) {
	if Cache == nil {
		return nil, fmt.Errorf("redis cache not initialized")
	}

	ctx := context.Background()
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	pattern := utils.UserChallengesAllKey(userID)
	var instances []*Instance

	iter := Cache.Scan(ctx, 0, pattern, 0).Iterator()
	for iter.Next(ctx) {
		userKey := iter.Val()
		instanceID, err := Cache.Get(ctx, userKey).Result()
		if err != nil {
			continue
		}

		key := utils.InstanceToKey(instanceID)
		data, err := Cache.Get(ctx, key).Bytes()
		if err != nil {
			continue
		}

		var instance Instance
		err = json.Unmarshal(data, &instance)
		if err != nil {
			continue
		}

		instances = append(instances, &instance)
	}

	return instances, nil
}

func GetAllInstances() ([]*Instance, error) {
	if Cache == nil {
		return nil, fmt.Errorf("redis cache not initialized")
	}

	ctx := context.Background()
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	instanceIDs, err := Cache.SMembers(ctx, utils.InstancesSetKey).Result()
	if err != nil {
		return nil, fmt.Errorf("failed to get instance IDs: %w", err)
	}

	var instances []*Instance
	for _, id := range instanceIDs {
		key := utils.InstanceToKey(id)
		data, err := Cache.Get(ctx, key).Bytes()
		if err != nil {
			continue
		}

		var instance Instance
		err = json.Unmarshal(data, &instance)
		if err != nil {
			continue
		}

		instances = append(instances, &instance)
	}

	return instances, nil
}

func GetChallengeInstances(challengeName string) ([]*Instance, error) {
	if Cache == nil {
		return nil, fmt.Errorf("redis cache not initialized")
	}

	ctx := context.Background()
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	instanceIDs, err := Cache.SMembers(ctx, utils.InstancesSetKey).Result()
	if err != nil {
		return nil, fmt.Errorf("failed to get instance IDs: %w", err)
	}

	var instances []*Instance
	for _, id := range instanceIDs {
		key := utils.InstanceToKey(id)
		data, err := Cache.Get(ctx, key).Bytes()
		if err != nil {
			continue
		}

		var instance Instance
		err = json.Unmarshal(data, &instance)
		if err != nil {
			continue
		}

		if instance.ChallengeName == challengeName {
			instances = append(instances, &instance)
		}
	}

	return instances, nil
}

func DeleteInstance(instanceID string) error {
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

	userKey := utils.UserChallengeToKey(instance.UserID, instance.ChallengeName)
	expiryKey := utils.InstanceExpiryToKey(instanceID)
	if err := Cache.Eval(ctx, `
		if redis.call("GET", KEYS[2]) == ARGV[1] then redis.call("DEL", KEYS[2]) end
		redis.call("DEL", KEYS[1], KEYS[3])
		redis.call("SREM", KEYS[4], ARGV[1])
		return 1`, []string{key, userKey, expiryKey, utils.InstancesSetKey}, instanceID).Err(); err != nil {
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
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	pattern := utils.UserChallengesAllKey(userID)
	count := 0

	iter := Cache.Scan(ctx, 0, pattern, 0).Iterator()
	for iter.Next(ctx) {
		count++
	}

	return count, nil
}

func GetInstanceTTL(instanceID string) (time.Duration, error) {
	if Cache == nil {
		return 0, fmt.Errorf("redis cache not initialized")
	}

	ctx := context.Background()
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	expiryKey := utils.InstanceExpiryToKey(instanceID)
	ttl, err := Cache.TTL(ctx, expiryKey).Result()
	if err != nil {
		return 0, fmt.Errorf("failed to get TTL: %w", err)
	}

	return ttl, nil
}

func QueueInstanceForDeletion(instanceID string) error {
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

	userKey := utils.UserChallengeToKey(instance.UserID, instance.ChallengeName)
	expiryKey := utils.InstanceExpiryToKey(instanceID)
	// The event can arrive after an extension or after a replacement has spawned.
	queued, err := Cache.Eval(ctx, `
		if redis.call("EXISTS", KEYS[3]) == 1 or redis.call("GET", KEYS[1]) ~= ARGV[2]
			or redis.call("SISMEMBER", KEYS[4], ARGV[1]) == 0 then return 0 end
		redis.call("LPUSH", KEYS[5], ARGV[2])
		redis.call("SREM", KEYS[4], ARGV[1])
		if redis.call("GET", KEYS[2]) == ARGV[1] then redis.call("DEL", KEYS[2]) end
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

func PopInstanceForDeletion() (*Instance, error) {
	if Cache == nil {
		return nil, fmt.Errorf("redis cache not initialized")
	}

	ctx := context.Background()
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	data, err := Cache.RPop(ctx, utils.InstanceDeletionQueue).Bytes()
	if err != nil {
		if err.Error() == "redis: nil" {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to pop from deletion queue: %w", err)
	}

	var instance Instance
	err = json.Unmarshal(data, &instance)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal instance from queue: %w", err)
	}

	log.Debugf("Popped instance %s from deletion queue", instance.InstanceID)
	return &instance, nil
}

func DeleteInstanceMetadata(instanceID string) error {
	if Cache == nil {
		return fmt.Errorf("redis cache not initialized")
	}

	ctx := context.Background()
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	key := utils.InstanceToKey(instanceID)
	expiryKey := utils.InstanceExpiryToKey(instanceID)

	pipe := Cache.TxPipeline()
	pipe.Del(ctx, key)
	pipe.Del(ctx, expiryKey)
	pipe.SRem(ctx, utils.InstancesSetKey, instanceID)

	_, err := pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to delete instance metadata: %w", err)
	}

	return nil
}

func RestoreQueuedInstance(instance *Instance) error {
	if Cache == nil {
		return fmt.Errorf("redis cache not initialized")
	}
	if instance == nil {
		return fmt.Errorf("instance is nil")
	}

	ctx := context.Background()
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	data, err := json.Marshal(instance)
	if err != nil {
		return fmt.Errorf("failed to marshal instance: %w", err)
	}

	pipe := Cache.TxPipeline()
	pipe.Set(ctx, utils.InstanceToKey(instance.InstanceID), data, 0)
	pipe.SAdd(ctx, utils.InstancesSetKey, instance.InstanceID)

	_, err = pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("failed to restore queued instance metadata: %w", err)
	}

	return nil
}

func GetDeletionQueueLength() (int64, error) {
	if Cache == nil {
		return 0, fmt.Errorf("redis cache not initialized")
	}

	ctx := context.Background()
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	return Cache.LLen(ctx, utils.InstanceDeletionQueue).Result()
}

func GetExpiredInstances() ([]*Instance, error) {
	if Cache == nil {
		return nil, fmt.Errorf("redis cache not initialized")
	}

	ctx := context.Background()
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	instanceIDs, err := Cache.SMembers(ctx, utils.InstancesSetKey).Result()
	if err != nil {
		return nil, fmt.Errorf("failed to get instance IDs: %w", err)
	}

	now := time.Now()
	var expired []*Instance

	for _, id := range instanceIDs {
		key := utils.InstanceToKey(id)
		data, err := Cache.Get(ctx, key).Bytes()
		if err != nil {
			return nil, fmt.Errorf("read expiring instance %s: %w", id, err)
		}

		var instance Instance
		err = json.Unmarshal(data, &instance)
		if err != nil {
			continue
		}

		if instance.ExpiresAt.Before(now) {
			expired = append(expired, &instance)
		}
	}

	return expired, nil
}
