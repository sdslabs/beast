package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/core/database"
	"github.com/sdslabs/beastv4/pkg/auth"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestAuthorizationStatusesAndRolesPostgres(t *testing.T) {
	dsn := os.Getenv("BEAST_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("set BEAST_TEST_PG_DSN to run auth status PostgreSQL tests")
	}
	db, err := gorm.Open(postgres.Open(dsn))
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	schema := fmt.Sprintf("beast_auth_status_%d", time.Now().UnixNano())
	if err := db.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Exec("DROP SCHEMA " + schema + " CASCADE").Error; _ = sqlDB.Close() })
	if err := db.Exec("SET search_path TO " + schema).Error; err != nil {
		t.Fatal(err)
	}
	oldDB, oldMux := database.Db, database.DBMux
	database.Db, database.DBMux = db, &sync.RWMutex{}
	t.Cleanup(func() { database.Db, database.DBMux = oldDB, oldMux })
	if err := db.AutoMigrate(&database.User{}); err != nil {
		t.Fatal(err)
	}
	auth.Init(1, 32, 60, "test-issuer", "test-secret", []string{core.USER_ROLES["author"], core.USER_ROLES["maintainer"]}, []string{core.USER_ROLES["admin"]}, []string{core.USER_ROLES["contestant"]})
	router := gin.New()
	router.GET("/ordinary", authorize, func(c *gin.Context) { c.Status(http.StatusNoContent) })
	router.GET("/management", managerAuthorize, func(c *gin.Context) {
		if _, ok := authenticatedManager(c); ok {
			c.Status(http.StatusNoContent)
		}
	})
	router.GET("/admin", adminAuthorize, func(c *gin.Context) { c.Status(http.StatusNoContent) })
	for _, role := range []string{"contestant", "author", "maintainer", "admin"} {
		user := database.User{Email: role + "@example.test", AuthModel: auth.AuthModel{Username: role, Role: core.USER_ROLES[role]}}
		if err := db.Create(&user).Error; err != nil {
			t.Fatal(err)
		}
		token, err := auth.GenerateJWT(user.AuthModel)
		if err != nil {
			t.Fatal(err)
		}
		for _, status := range []uint{0, 1, 2, 3} {
			if err := db.Model(&user).Update("status", status).Error; err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{"/ordinary", "/management", "/admin"} {
				request := httptest.NewRequest(http.MethodGet, path, nil)
				request.Header.Set("Authorization", "Bearer "+token)
				response := httptest.NewRecorder()
				router.ServeHTTP(response, request)
				want := http.StatusUnauthorized
				if (status == 0 || status == 2) && (path == "/ordinary" || path == "/management" && role != "contestant" || path == "/admin" && role == "admin") {
					want = http.StatusNoContent
				}
				if response.Code != want {
					t.Errorf("role=%s status=%d path=%s: got %d, want %d: %s", role, status, path, response.Code, want, response.Body.String())
				}
			}
		}
		// A status fix must not make tokens survive a role change.
		if err := db.Model(&user).Updates(map[string]interface{}{"status": 2, "role": "changed-role"}).Error; err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodGet, "/ordinary", nil)
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != http.StatusUnauthorized {
			t.Fatalf("token survived role change: %d", response.Code)
		}
	}
}
