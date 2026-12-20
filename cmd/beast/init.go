package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/lib/pq"
	"github.com/redis/go-redis/v9"
	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	coreUtils "github.com/sdslabs/beastv4/core/utils"
	"github.com/sdslabs/beastv4/pkg/cr"
	"github.com/sdslabs/beastv4/utils"
	log "github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
)

const (
	COLOR_GREEN string = "\u001B[92m"
	RESET       string = "\u001B[0m"
	BLINK_ON    string = "\u001B[5m"
	BLINK_OFF   string = "\u001B[25m"
)

func initDirectories() error {
	log.Infoln("Creating beast directories...")

	directories := []string{
		filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_CACHE_DIR),
		filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_REMOTES_DIR),
		filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_UPLOADS_DIR),
		filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_SCRIPTS_DIR),
		filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_SECRETS_DIR),
		filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR),
		filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_ASSETS_DIR, core.BEAST_LOGO_DIR),
		filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_ASSETS_DIR, core.BEAST_EMAIL_TEMPLATE_DIR),
	}

	for _, dir := range directories {
		err := os.MkdirAll(dir, 0755)
		if err != nil {
			return err
		}
	}

	return nil
}

func checkDockerDaemon() error {
	log.Infoln("Checking docker daemon...")
	if err := cr.PingDaemon(); err != nil {
		return fmt.Errorf("connect to Docker daemon: %w", err)
	}
	return nil
}

func installAir() error {
	if isNonInteractive() {
		log.Infoln("Non-interactive mode: skipping air installation...")
		return nil
	}
	log.Infoln("Installing air for live reloading...")

	gopath, err := exec.Command("go", "env", "GOPATH").Output()
	if err != nil {
		log.Warnf("Could not determine GOPATH for air (%v); skipping", err)
		return nil
	}
	binDir := filepath.Join(strings.TrimSpace(string(gopath)), "bin")
	if _, err := os.Stat(filepath.Join(binDir, "air")); err == nil {
		log.Infoln("Air is already installed, skipping...")
		return nil
	}

	resp, err := http.Get("https://raw.githubusercontent.com/cosmtrek/air/master/install.sh")
	if err != nil {
		log.Warnf("Could not download air installer (%v); skipping", err)
		return nil
	}
	defer resp.Body.Close()

	install := "install.sh"
	out, err := os.Create(install)
	if err != nil {
		return err
	}
	defer out.Close()

	defer os.Remove(install)

	if _, err = io.Copy(out, resp.Body); err != nil {
		return err
	}

	cmd := exec.Command("sh", install, "-b", binDir)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	return cmd.Run()
}

func createBeastRedisUser(cache *redis.Client, configuration *config.RedisConfig) error {
	ctx := context.Background()
	log.Warnln("Beast expects Redis ACLs to be enabled. If ACLs are not configured, some features may not function correctly.")

	result, err := cache.ACLUsers(ctx).Result()
	if err != nil {
		return err
	}

	for _, user := range result {
		if user == configuration.User {
			log.Infoln(fmt.Sprintf("Redis user %s already exists", configuration.User))
			break
		}
	}

	if configuration.User == "" || configuration.User == "default" || configuration.Password == "" {
		return fmt.Errorf("a dedicated Redis account and password are required")
	}
	_, err = cache.ACLSetUser(ctx, configuration.User, "reset", "on", ">"+configuration.Password,
		"~beast:*", fmt.Sprintf("&__keyevent@%d__:expired", configuration.DB),
		"+ping", "+select", "+client|setinfo", "+get", "+set", "+del", "+exists", "+expire", "+pexpire", "+ttl", "+scan",
		"+sadd", "+srem", "+smembers", "+sismember", "+lpush", "+rpop", "+llen",
		"+eval", "+multi", "+exec", "+discard", "+psubscribe", "+punsubscribe", "+config|get", "+config|set",
		"+dump", "+pttl", "+restore", "+flushdb", "+psync", "+replconf").Result()
	if err != nil {
		return err
	}
	log.Infoln(fmt.Sprintf("Initialised redis user %s", configuration.User))

	err = cache.Do(ctx, "acl", "save").Err()
	if err != nil {
		if strings.Contains(err.Error(), "not configured to use an ACL file") {
			log.Warnln("Redis is not configured with an ACL file, falling back to CONFIG REWRITE to persist users...")
			if rewriteErr := cache.Do(ctx, "config", "rewrite").Err(); rewriteErr != nil {
				return fmt.Errorf("persist Redis service account: %w", rewriteErr)
			} else {
				log.Infoln("Successfully persisted ACL configuration via CONFIG REWRITE")
			}
		} else {
			return fmt.Errorf("error while trying to save the acl file: %s", err.Error())
		}
	}

	return nil
}

func initCache() error {
	log.Infoln("Initializing cache...")

	redisConfig := config.Cfg.RedisConf

	// First check if cache is already accessible with the configured user
	testCache := redis.NewClient(&redis.Options{
		Addr:     fmt.Sprintf("%s:%s", redisConfig.Host, redisConfig.Port),
		Username: redisConfig.User,
		Password: redisConfig.Password,
	})
	if _, pingErr := testCache.Ping(context.Background()).Result(); pingErr == nil {
		log.Infoln("Successfully connected to Redis cache with configured beast user!")
		testCache.Close()
		return nil
	}
	testCache.Close()

	var cache *redis.Client
	if redisConfig.DefaultPassword != "" {
		cache = redis.NewClient(&redis.Options{
			Addr:     fmt.Sprintf("%s:%s", redisConfig.Host, redisConfig.Port),
			Username: core.REDIS_DEFAULT_USER,
			Password: redisConfig.DefaultPassword,
		})
	} else if !isNonInteractive() && utils.PromptBinary("Do you use password authentication for the redis default user?") {
		cache = redis.NewClient(&redis.Options{
			Addr:     fmt.Sprintf("%s:%s", redisConfig.Host, redisConfig.Port),
			Username: core.REDIS_DEFAULT_USER,
			Password: utils.PromptSecret("Enter default redis user password"),
		})
	} else {
		cache = redis.NewClient(&redis.Options{
			Addr:     fmt.Sprintf("%s:%s", redisConfig.Host, redisConfig.Port),
			Username: core.REDIS_DEFAULT_USER,
		})
	}

	_, err := cache.Ping(context.Background()).Result()
	if err != nil {
		return fmt.Errorf("failed to connected to redis: %s", err.Error())
	}

	defer cache.Close()
	return createBeastRedisUser(cache, &config.Cfg.RedisConf)
}

func createBeastDbUser(db *sql.DB, configuration *config.PsqlConfig) error {
	if !isNonInteractive() {
		if result := utils.PromptBinary("Create default beast postgres user?"); !result {
			return errors.New("failed to create database")
		}
	}

	_, err := db.Exec(fmt.Sprintf("CREATE USER %s WITH PASSWORD %s;", pq.QuoteIdentifier(configuration.User), utils.QuoteLiteral(configuration.Password)))
	return err
}

func createBeastDatabase(db *sql.DB, configuration *config.PsqlConfig) error {
	if !isNonInteractive() {
		if result := utils.PromptBinary("Create default beast postgres database?"); !result {
			return errors.New("failed to create database")
		}
	}

	_, err := db.Exec(fmt.Sprintf("CREATE DATABASE %s", pq.QuoteIdentifier(configuration.Dbname)))
	return err
}

func dbUserCheck() (bool, error) {
	current, err := user.Current()
	if err != nil {
		return false, err
	}

	return current.Username == core.POSTGRES_SUPER_USER, nil
}

func initDb() error {
	log.Infoln("Initializing database...")

	configuration := config.Cfg.PsqlConf

	// First check if database is already accessible with the configured user
	testDsn := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
		configuration.Host, configuration.Port, configuration.User, configuration.Password, configuration.Dbname, configuration.SslMode)
	if testDb, err := sql.Open("pgx", testDsn); err == nil {
		if pingErr := testDb.Ping(); pingErr == nil {
			log.Infoln("Successfully connected to database with configured beast user!")
			testDb.Close()
			return nil
		}
		testDb.Close()
	}

	isPostgres, err := dbUserCheck()
	if err != nil {
		return err
	}

	var db *sql.DB
	if isPostgres {
		log.Infoln("Attempting to connect to postgres as postgres super user...")

		dsn := fmt.Sprintf("host=%s port=%s user=%s dbname=%s sslmode=%s", configuration.Host, configuration.Port, "postgres", "postgres", "disable")
		db, err = sql.Open("pgx", dsn)

		if err != nil {
			return err
		}
	} else {
		log.Warnln("Current user is not postgres super user...")

		if !isNonInteractive() && utils.PromptBinary("Do you use password authentication for the postgres super user?") {
			password := utils.PromptSecret("Enter postgres super user password (leave blank if none):")

			dsn := fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=%s", configuration.Host, configuration.Port, "postgres", password, "postgres", "disable")
			db, err = sql.Open("pgx", dsn)

			if err != nil {
				return err
			}
		} else {
			log.Errorln("Cannot continue with postgres setup... Please run this command as the postgres super user (preferred) or use password authentication.")
			return errors.New("failed to initialize database")
		}
	}

	defer db.Close()

	var exists int
	err = db.QueryRow("SELECT 1 FROM pg_roles WHERE rolname = $1", configuration.User).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		if err = createBeastDbUser(db, &configuration); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		log.Infoln(fmt.Sprintf("User %s already exists", configuration.User))
	}

	log.Infoln(fmt.Sprintf("Changing password for user %s", configuration.User))
	query := fmt.Sprintf("ALTER USER %s WITH PASSWORD %s", pq.QuoteIdentifier(configuration.User), utils.QuoteLiteral(configuration.Password))
	_, err = db.Exec(query)
	if err != nil {
		return err
	}

	err = db.QueryRow("SELECT 1 FROM pg_database WHERE datname = $1", configuration.Dbname).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		if err = createBeastDatabase(db, &configuration); err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else {
		log.Infoln(fmt.Sprintf("Database %s already exists", configuration.Dbname))
	}

	_, err = db.Exec(fmt.Sprintf("ALTER DATABASE %s OWNER TO %s", pq.QuoteIdentifier(configuration.Dbname), pq.QuoteIdentifier(configuration.User)))
	if err != nil {
		return err
	}

	log.Infoln(fmt.Sprintf("%s set as owner of database %s", configuration.User, configuration.Dbname))
	return nil
}

func initAdmin() error {
	if isNonInteractive() {
		log.Infoln("Non-interactive mode: skipping admin user prompt")
		return nil
	}
	if result := utils.PromptBinary("Create an administrative user for beast?"); result {
		config.InitConfig()

		name := utils.PromptString("Enter admin name")
		if name == "" {
			return errors.New("admin name is required")
		}

		email := utils.PromptString("Enter admin email")
		if email == "" {
			return errors.New("admin email is required")
		}

		username := utils.PromptString("Enter admin username")
		if username == "" {
			return errors.New("admin username is required")
		}

		password := utils.PromptSecret("Enter admin password")
		if password == "" {
			return errors.New("admin password is required")
		}

		publicKeyPath, err := utils.PromptPublicKeyFile()
		if err != nil {
			return err
		}
		if publicKeyPath == "" {
			log.Warnln("No public key provided... proceeding without it")
		}

		database.Init()

		createAuthorAdminPrereq()
		if err := coreUtils.CreateAdminOrAuthor(name, username, email, publicKeyPath, password, "admin"); err != nil {
			return err
		}
	}

	return nil
}

func runBeastBootsteps() error {
	log.Infoln("Setting up sample environment for beast...")

	if err := initDirectories(); err != nil {
		return err
	}

	log.Infoln(fmt.Sprintf("Created %s directory", core.BEAST_GLOBAL_DIR))

	if err := initBeastConfig(); err != nil {
		return err
	}

	log.Infoln(fmt.Sprintf("Beast global config file initiliazed at %s", BEAST_GLOBAL_CONFIG))

	if err := checkDockerDaemon(); err != nil {
		return err
	}

	log.Infoln("Verified Docker Daemon running")

	if err := installAir(); err != nil {
		return err
	}

	log.Infoln("Successfully installed air for live reloading...")

	config.InitConfig()

	if err := initCache(); err != nil {
		return err
	}

	log.Infoln("Verified redis setup for beast")

	if err := initDb(); err != nil {
		return err
	}

	log.Infoln("Verified postgres setup for beast")

	if err := initAdmin(); err != nil {
		return err
	}

	log.Infoln("Verified administrative preferences")

	return nil
}

var initCmd = &cobra.Command{
	Use:   "init",
	Short: "Set up Beast and check its dependencies",
	Long:  "Creates the Beast configuration and verifies Docker, PostgreSQL, Redis, and administrative settings.",

	RunE: func(cmd *cobra.Command, args []string) error {
		if err := runBeastBootsteps(); err != nil {
			return fmt.Errorf("initialize Beast: %w", err)
		}

		log.Infoln(COLOR_GREEN + "Please run beast server by following command:-" + RESET)
		log.Infoln(COLOR_GREEN + "******************" + RESET)
		log.Infoln(COLOR_GREEN + "*  " + BLINK_ON + "beast run -v" + BLINK_OFF + "  *" + RESET)
		log.Infoln(COLOR_GREEN + "******************" + RESET)
		return nil
	},
}
