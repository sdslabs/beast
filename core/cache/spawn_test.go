package cache

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sdslabs/beastv4/utils"
)

func TestSpawnReservationOwnership(t *testing.T) {
	defer setupRedisIntegrationTest(t)()
	user := uuid.NewString()
	first, err := ReserveSpawn(user)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReserveSpawn(user); err == nil {
		t.Fatal("permitted concurrent spawn")
	}
	ctx := context.Background()
	if err := Cache.Del(ctx, first.key()).Err(); err != nil {
		t.Fatal(err)
	}
	second, err := ReserveSpawn(user)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Release()
	first.Release()
	i := Instance{InstanceID: uuid.NewString(), UserID: user, ChallengeName: "test"}
	if err := Cache.Set(ctx, utils.InstanceSpawningToKey(i.InstanceID), "1", time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	if err := first.Publish(&i, time.Minute); err == nil {
		t.Fatal("stale owner published an instance")
	}
	if err := second.Publish(&i, time.Minute); err != nil {
		t.Fatal(err)
	}
	defer DeleteInstance(i.InstanceID)
	if got, err := GetUserInstance(user, "test"); err != nil || got.InstanceID != i.InstanceID {
		t.Fatalf("missing published instance: %v, %v", got, err)
	}
}
