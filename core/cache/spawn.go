package cache

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/sdslabs/beastv4/utils"
	log "github.com/sirupsen/logrus"
)

// SpawnReservation serializes the duplicate and quota checks for a user, even
// across different challenges. Its timeout bounds recovery after a crash.
type SpawnReservation struct {
	user, token string
}

func (r SpawnReservation) key() string { return "beast:spawn_lock:" + r.user }

func ReserveSpawn(user string) (SpawnReservation, error) {
	r := SpawnReservation{user: user, token: uuid.NewString()}
	if Cache == nil {
		return r, fmt.Errorf("redis cache not initialized")
	}
	ok, err := Cache.SetNX(context.Background(), r.key(), r.token, 10*time.Minute).Result()
	if err != nil {
		return r, fmt.Errorf("reserve spawn: %w", err)
	}
	if !ok {
		return r, fmt.Errorf("another instance is already starting for this user")
	}
	return r, nil
}

func (r SpawnReservation) Release() {
	err := Cache.Eval(context.Background(), `
		if redis.call("GET", KEYS[1]) == ARGV[1] then return redis.call("DEL", KEYS[1]) end
		return 0`, []string{r.key()}, r.token).Err()
	if err != nil {
		log.Warnf("release spawn reservation: %v", err)
	}
}

func (r SpawnReservation) Publish(instance *Instance, ttl time.Duration) error {
	if instance.UserID != r.user || ttl.Milliseconds() <= 0 {
		return fmt.Errorf("invalid spawn owner or lifetime")
	}
	data, err := json.Marshal(instance)
	if err != nil {
		return err
	}
	id := instance.InstanceID
	keys := []string{r.key(), utils.UserChallengeToKey(r.user, instance.ChallengeName),
		utils.InstanceToKey(id), utils.InstanceExpiryToKey(id), utils.InstancesSetKey, utils.InstanceSpawningToKey(id)}
	ok, err := Cache.Eval(context.Background(), `
		if redis.call("GET", KEYS[1]) ~= ARGV[1] or redis.call("EXISTS", KEYS[2], KEYS[3]) > 0
			or redis.call("EXISTS", KEYS[6]) == 0 then return 0 end
		redis.call("SET", KEYS[2], ARGV[2], "PX", ARGV[4])
		redis.call("SET", KEYS[3], ARGV[3])
		redis.call("SET", KEYS[4], ARGV[2], "PX", ARGV[4])
		redis.call("SADD", KEYS[5], ARGV[2])
		redis.call("DEL", KEYS[6])
		return 1`, keys, r.token, id, data, ttl.Milliseconds()).Int()
	if err != nil {
		return err
	}
	if ok != 1 {
		return fmt.Errorf("spawn reservation expired or instance already exists")
	}
	return nil
}
