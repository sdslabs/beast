package cache

import (
	"context"
	"fmt"
	"strconv"

	"github.com/sdslabs/beastv4/utils"
)

const reservePortsScript = `
local hostKey = KEYS[1]
local firstPort = tonumber(ARGV[1])
local portRange = tonumber(ARGV[2])
local count = tonumber(ARGV[3])
local selected = {}

for offset = 0, portRange - 1 do
	local port = firstPort + offset
	if redis.call("SISMEMBER", hostKey, port) == 0 then
		table.insert(selected, port)
		if #selected == count then
			break
		end
	end
end

if #selected < count then
	return {}
end

for _, port in ipairs(selected) do
	redis.call("SADD", hostKey, port)
end

return selected
`

const freeContainerPortsScript = `
local ports = redis.call("SMEMBERS", KEYS[2])
for _, port in ipairs(ports) do
	redis.call("SREM", KEYS[1], port)
end
redis.call("DEL", KEYS[2])
return ports
`

func GetFreePortsOnHost(host string, firstPort uint32, portRange uint32, count int) ([]uint32, error) {
	if Cache == nil {
		return nil, fmt.Errorf("redis cache not initialized")
	}

	if count <= 0 {
		return []uint32{}, nil
	}

	ctx := context.Background()
	hostKey := utils.HostToKey(host)

	result, err := Cache.Eval(ctx, reservePortsScript, []string{hostKey}, firstPort, portRange, count).Result()
	if err != nil {
		return nil, err
	}

	values, ok := result.([]interface{})
	if !ok || len(values) != count {
		return nil, fmt.Errorf("no free port found on host: %s", host)
	}

	ports := make([]uint32, len(values))
	for i, value := range values {
		port, err := redisValueToUint32(value)
		if err != nil {
			return nil, err
		}
		ports[i] = port
	}

	return ports, nil
}

func AssignPortsOnHostToContainer(host string, containerId string, ports []uint32) error {
	if Cache == nil {
		return fmt.Errorf("redis cache not initialized")
	}
	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	return Cache.SAdd(context.Background(), utils.ContainerToKey(host, containerId), portArgs(ports)...).Err()
}

func portArgs(ports []uint32) []any {
	args := make([]any, len(ports))
	for i, p := range ports {
		args[i] = p
	}
	return args
}

func redisValueToUint32(value interface{}) (uint32, error) {
	switch v := value.(type) {
	case int64:
		return uint32(v), nil
	case string:
		port, err := strconv.ParseUint(v, 10, 32)
		return uint32(port), err
	case []byte:
		port, err := strconv.ParseUint(string(v), 10, 32)
		return uint32(port), err
	default:
		return 0, fmt.Errorf("unexpected Redis port value %T", value)
	}
}

func FreePortsOnHost(host string, ports []uint32) error {
	if Cache == nil {
		return fmt.Errorf("redis cache not initialized")
	}

	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	return Cache.SRem(context.Background(), utils.HostToKey(host), portArgs(ports)...).Err()
}

// FreeContainerPortsOnHost frees all allocated host ports on a machine, at present occupied by a container
func FreeContainerPortsOnHost(host string, containerId string) error {
	if Cache == nil {
		return fmt.Errorf("redis cache not initialized")
	}

	CacheMutex.Lock()
	defer CacheMutex.Unlock()

	ctx := context.Background()
	hostKey := utils.HostToKey(host)
	instanceKey := utils.ContainerToKey(host, containerId)

	return Cache.Eval(ctx, freeContainerPortsScript, []string{hostKey, instanceKey}).Err()
}
