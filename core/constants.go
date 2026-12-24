package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var (
	// BEAST_GLOBAL_DIR should always be used only on local deployment
	BEAST_GLOBAL_DIR = mustResolveBeastHome()
	BEAST_TEMP_DIR   = filepath.Join(os.TempDir(), "beast")
)

// ResolveBeastHome follows setup.sh: a nonempty BEAST_HOME takes precedence,
// otherwise use HOME/.beast. Paths are made absolute, resolving existing symlink
// components before processing .., just like scripts/teardown.sh. Missing children
// are allowed; shell-style variables and tildes in BEAST_HOME are literal.
func ResolveBeastHome() (string, error) {
	home := os.Getenv("BEAST_HOME")
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve Beast home: %w", err)
		}
		// Do not clean away .. before resolving symlinks in HOME either.
		home = userHome + string(filepath.Separator) + ".beast"
	}
	resolved, err := resolveBeastHomePath(home)
	if err != nil {
		return "", fmt.Errorf("resolve Beast home %q: %w", home, err)
	}
	return resolved, nil
}

// Keep component ordering and the link limit aligned with teardown's canonical_path.
func resolveBeastHomePath(pending string) (string, error) {
	separator := string(filepath.Separator)
	if !filepath.IsAbs(pending) {
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		pending = cwd + separator + pending
	}
	resolved := separator
	links := 0
	for pending != "" {
		component, rest, _ := strings.Cut(pending, separator)
		pending = rest
		switch component {
		case "", ".":
			continue
		case "..":
			resolved = filepath.Dir(resolved)
			continue
		}
		candidate := filepath.Join(resolved, component)
		info, err := os.Lstat(candidate)
		if err != nil && !os.IsNotExist(err) {
			return "", err
		}
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			links++
			if links > 40 {
				return "", fmt.Errorf("too many symbolic links (limit 40)")
			}
			target, err := os.Readlink(candidate)
			if err != nil {
				return "", err
			}
			if filepath.IsAbs(target) {
				resolved = separator
			}
			if pending != "" {
				target += separator + pending
			}
			pending = target
			continue
		}
		if err == nil && !info.IsDir() && pending != "" {
			return "", fmt.Errorf("path component %q is not a directory", candidate)
		}
		resolved = candidate
	}
	return resolved, nil
}

func mustResolveBeastHome() string {
	home, err := ResolveBeastHome()
	if err != nil {
		// Never silently fall back to a data directory in the working directory.
		panic(err)
	}
	return home
}

const ( //names
	BEAST_LOCAL_SERVER          string = "BEAST_LOCAL_SERVER"
	CHALLENGE_CONFIG_FILE_NAME  string = "beast.toml"
	BEAST_CONFIG_FILE_NAME      string = "config.toml"
	BEAST_EX_CONFIG_FILE_NAME   string = "example.config.toml"
	BEAST_LOG_FILE              string = "beast.log"
	BEAST_CHEAT_LOG_FILE        string = "cheat.log"
	BEAST_FLAG_LOG_FILE         string = "flag.log"
	BEAST_DATABASE              string = "beast.db"
	DEFAULT_CHALLENGE_NAME      string = "Backdoor-Challenge"
	DEFAULT_AUTHOR_NAME         string = "ghost"
	GIT_REMOTE_DEFAULT_BRANCH   string = "master"
	GIT_DEFAULT_REMOTE          string = "origin"
	DEFAULT_DOCKER_FILE         string = "Dockerfile"
	BEAST_REMOTE_CHALLENGE_DIR  string = "challenges"
	BEAST_STATIC_CONTAINER_NAME string = "beast-static"
	BEAST_STATIC_FOLDER         string = "static"
	PUBLIC                      string = "public"
	HIDDEN                      string = ".hidden"
	ISSUER                      string = "beast-sds"
	DELIMITER                   string = "::::"
	LOCALHOST                   string = "localhost"
	LOCALHOST_IP                string = "127.0.0.1"
	BEAST_REMOTE_GLOBAL_DIR     string = ".beast" // Relative to the remote SSH user's home directory.
	DOCKER_PID                  string = "/var/run/docker.pid"
	BEAST_GRAPH_CACHE           string = "graph_cache.json"
	BEAST_LEADERBOARD_CACHE     string = "leaderboard.json"
	POSTGRES_SUPER_USER         string = "postgres"
	REDIS_DEFAULT_USER          string = "default"
	SAD_CHECK_SCRIPT            string = "check.sh"
	SAD_CHECKER_DIR             string = "checker"
	SSH_CONTAINER_COMPOSE       string = "ssh" // Compose service that players SSH into.
)

const ( //paths
	BEAST_DOCKER_CHALLENGE_DIR     string = "/challenge"
	BEAST_CHALLENGE_LOGS_DIR       string = "logs"
	BEAST_STAGING_DIR              string = "staging"
	BEAST_REMOTES_DIR              string = "remote"
	BEAST_STAGING_AREA_MOUNT_POINT string = "/beast"
	BEAST_UPLOADS_DIR              string = "uploads"
	BEAST_ASSETS_DIR               string = "assets"
	BEAST_LOGO_DIR                 string = "logo"
	BEAST_EMAIL_TEMPLATE_DIR       string = "mailTemplates"
	BEAST_SECRETS_DIR              string = "secrets"
	BEAST_EXAMPLE_DIR              string = "_examples"
	BEAST_CACHE_DIR                string = "cache"
	BEAST_BACKUP_DIR               string = "backup"
	DB_BACKUP_DIR                  string = "db"
	CACHE_BACKUP_DIR               string = "cache"
)

const ( //chall types
	STATIC_CHALLENGE_TYPE_NAME  string = "static"
	SERVICE_CHALLENGE_TYPE_NAME string = "service"
	WEB_CHALLENGE_TYPE_NAME     string = "web"
	BARE_CHALLENGE_TYPE_NAME    string = "bare"
)

const ( // chall actions
	MANAGE_ACTION_UNDEPLOY string = "undeploy"
	MANAGE_ACTION_DEPLOY   string = "deploy"
	MANAGE_ACTION_PURGE    string = "purge"
	MANAGE_ACTION_REDEPLOY string = "redeploy"
	MANAGE_ACTION_SHOW     string = "show"
)

const ( // chall env
	MAX_PORT_PER_CHALL           uint32 = 3
	BEAST_CHALLENGES_STATIC_PORT uint32 = 8034
	BEAST_STATIC_CONTAINER_PORT  uint32 = 8080
	DEFAULT_BASE_IMAGE           string = "ubuntu:24.04"
	DEFAULT_XINETD_CONF_FILE     string = "xinetd.conf"
	ALLOWED_MIN_PORT_VALUE       uint32 = 10000
	ALLOWED_MAX_PORT_VALUE       uint32 = 20000
	HYDRA_NETWORK_NAME           string = "hydra-net"
	HYDRA_BRIDGE_NAME            string = "hydra0"
)
const ( // default config

	MAX_QUEUE_SIZE           uint32  = 100
	DEFAULT_TICKER_FREQUENCY int     = 1500
	DEFAULT_PROBE_TIMEOUT    int     = 10
	DEFAULT_USER_NAME        string  = "ghost"
	DEFAULT_USER_EMAIL       string  = "ghost@ghost.com"
	DEFAULT_CPU_SHARE        int64   = (1 << 9)
	DEFAULT_MEMORY_LIMIT     int64   = (1 << 29)
	DEFAULT_PIDS_LIMIT       int64   = 100
	DEFAULT_CPU_LIMIT        float32 = .25
	ITERATIONS               int     = 65536
	HASH_LENGTH              int     = 32
	TIMEPERIOD               int64   = 6 * 60 * 60
	SSH_PORT                 uint32  = 22
)

const ( // roles
	ADMIN   int = 1 << 0
	MANAGER int = 1 << 1
	USER    int = 1 << 2
)

const (
	DEFAULT_MINIMUM_EXTEND_TIME        int64 = 300
	DEFAULT_MAXIMUM_EXTEND_TIME        int64 = 600
	DEFAULT_MAXIMUM_INSTANCES_PER_USER int   = 3
)

var (
	DEFAULT_REMOTE_PERIODIC_SYNC_TIME = time.Second * 120
	DEFAULT_HEALTH_CHECK_TIME         = time.Second * 30
)

var DEPLOY_STATUS = map[string]string{
	"undeployed": "Undeployed",
	"staging":    "Staging",
	"committing": "Commiting",
	"deploying":  "Deploying",
	"deployed":   "Deployed",
	"building":   "Building",
}

var DEPLOYMENT_TYPES = map[string]string{
	"docker_compose":  "docker_compose",
	"standard_docker": "standard_docker",
}

var USER_ROLES = map[string]string{
	"contestant": "contestant",
	"admin":      "admin",
	"author":     "author",
	"maintainer": "maintainer",
}

// Available challenge types
var AVAILABLE_CHALLENGE_TYPES = []string{STATIC_CHALLENGE_TYPE_NAME, SERVICE_CHALLENGE_TYPE_NAME, BARE_CHALLENGE_TYPE_NAME, WEB_CHALLENGE_TYPE_NAME}

var DockerBaseImageForWebChall = map[string]map[string]map[string]string{
	"php": {
		"8.2": {
			"cli":     "php:8.2-cli",
			"apache":  "php:8.2-apache",
			"fpm":     "php:8.2-fpm",
			"nginx":   "php:8.2-fpm",
			"default": "php:8.2-cli",
		},
		"default": {
			"default": "php:8.2-cli",
		},
	},
	"node": {
		"20": {
			"default": "node:20-bookworm",
		},
		"22": {
			"default": "node:22-bookworm",
		},
		"default": {
			"default": "node:20-bookworm",
		},
	},
	"python": {
		"3.11": {
			"flask":   "python:3.11-bookworm",
			"django":  "python:3.11-bookworm",
			"default": "python:3.11-bookworm",
		},
		"3.12": {
			"flask":   "python:3.12-bookworm",
			"django":  "python:3.12-bookworm",
			"default": "python:3.12-bookworm",
		},
		"default": {
			"default": "python:3.12-bookworm",
		},
	},
	"default": {
		"default": {
			"default": DEFAULT_BASE_IMAGE,
		},
	},
}

var USER_STATUS = map[string]string{
	"ban":    "ban",
	"unban":  "unban",
	"hide":   "hide",
	"unhide": "unhide",
}

const (
	LEADERBOARD_SIZE       = 25
	LEADERBOARD_GRAPH_SIZE = 12
	SUBMISSIONS_PAGE_SIZE  = 10
)

var NOTIFICATION_SERVICES = []string{
	"slack",
	"discord",
}

const MappingDelimiter = ":"
