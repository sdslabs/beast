package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/core/cache"
	"github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	"github.com/sdslabs/beastv4/core/manager"
	"github.com/sdslabs/beastv4/pkg/auth"
	"github.com/sdslabs/beastv4/pkg/cr"
	"github.com/sdslabs/beastv4/pkg/remoteManager"
	"gorm.io/gorm"
)

const (
	maxExecRequestBytes  = 32 << 10
	maxExecArguments     = 64
	maxExecArgumentBytes = 16 << 10
	defaultExecTimeout   = 30
	maxExecTimeout       = 300
)

type ExecChallengeRequest struct {
	Command    []string `json:"command"`
	InstanceID string   `json:"instance_id,omitempty"`
	// TimeoutSeconds bounds the output attachment, not command lifetime. The command may continue after timeout.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

type ExecChallengeResponse struct {
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	ExitCode  int    `json:"exit_code"`
	Truncated bool   `json:"truncated"`
}

func (request *ExecChallengeRequest) validate() error {
	if len(request.Command) == 0 || len(request.Command) > maxExecArguments {
		return errors.New("command must contain between 1 and 64 arguments")
	}
	totalBytes := 0
	for index, argument := range request.Command {
		if index == 0 && argument == "" {
			return errors.New("command executable cannot be empty")
		}
		if strings.IndexByte(argument, 0) >= 0 {
			return errors.New("command arguments cannot contain NUL bytes")
		}
		totalBytes += len(argument)
	}
	if totalBytes > maxExecArgumentBytes {
		return errors.New("command arguments exceed 16 KiB")
	}
	if request.TimeoutSeconds == 0 {
		request.TimeoutSeconds = defaultExecTimeout
	}
	if request.TimeoutSeconds < 1 || request.TimeoutSeconds > maxExecTimeout {
		return errors.New("timeout_seconds must be between 1 and 300")
	}
	return nil
}

func execErrorResponse(err error) (int, string) {
	if errors.Is(err, context.DeadlineExceeded) {
		return http.StatusGatewayTimeout, "container exec output attachment timed out; command may continue running"
	}
	var attachmentErr *cr.ExecAttachmentError
	if errors.As(err, &attachmentErr) || errors.Is(err, context.Canceled) {
		return http.StatusBadGateway, "container exec output attachment interrupted; command may continue running"
	}
	// Remote transports may lose confirmation after starting an exec too.
	return http.StatusBadGateway, "container exec or output attachment failed; command may continue running"
}

func userCanExecChallenge(user database.User, challenge database.Challenge, maintainer bool) bool {
	if !auth.UserStatusAllowsAccess(user.Status) {
		return false
	}
	if user.Role == core.USER_ROLES["admin"] {
		return true
	}
	if user.Role != core.USER_ROLES["author"] && user.Role != core.USER_ROLES["maintainer"] {
		return false
	}
	return challenge.AuthorID == user.ID || maintainer
}

// @Summary Execute an argument-vector command in an owned challenge container
// @Description timeout_seconds limits only the exec output attachment. A timeout or attachment failure does not terminate the command; it may continue running in the container.
// @Tags manage
// @Accept json
// @Produce json
// @Param name path string true "Challenge name"
// @Param request body api.ExecChallengeRequest true "Bounded exec request"
// @Security ApiKeyAuth
// @Success 200 {object} api.ExecChallengeResponse
// @Failure 400 {object} api.HTTPErrorResp
// @Failure 403 {object} api.HTTPErrorResp
// @Failure 502 {object} api.HTTPErrorResp "Execution or attachment failed; command may continue running"
// @Failure 504 {object} api.HTTPErrorResp "Output attachment timed out; command may continue running"
// @Router /api/manage/challenge/{name}/exec [post]
func execChallengeHandler(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxExecRequestBytes)
	var request ExecChallengeRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, HTTPErrorResp{Error: "invalid exec request"})
		return
	}
	if err := request.validate(); err != nil {
		c.JSON(http.StatusBadRequest, HTTPErrorResp{Error: err.Error()})
		return
	}

	claimsValue, exists := c.Get("authClaims")
	claims, validClaims := claimsValue.(*auth.CustomClaims)
	if !exists || !validClaims {
		c.JSON(http.StatusUnauthorized, HTTPErrorResp{Error: "verified authentication claims are required"})
		return
	}
	user, err := database.QueryFirstUserEntry("username", claims.User)
	if err != nil || user.ID == 0 || user.Role != claims.Role {
		c.JSON(http.StatusForbidden, HTTPErrorResp{Error: "user is not authorized for container execution"})
		return
	}
	challenge, err := database.QueryFirstChallengeEntry("name", c.Param("name"))
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, HTTPErrorResp{Error: "challenge not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, HTTPErrorResp{Error: "failed to query challenge"})
		return
	}
	maintainer, err := database.IsChallengeMaintainer(user.ID, challenge.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, HTTPErrorResp{Error: "failed to authorize challenge access"})
		return
	}
	if !userCanExecChallenge(user, challenge, maintainer) {
		c.JSON(http.StatusForbidden, HTTPErrorResp{Error: "challenge execution access denied"})
		return
	}
	if challenge.Status != core.DEPLOY_STATUS["deployed"] || challenge.Type == core.STATIC_CHALLENGE_TYPE_NAME {
		c.JSON(http.StatusConflict, HTTPErrorResp{Error: "challenge does not have a running container"})
		return
	}

	containerID := challenge.ContainerId
	serverName := challenge.ServerDeployed
	if challenge.Instanced {
		if request.InstanceID == "" {
			c.JSON(http.StatusBadRequest, HTTPErrorResp{Error: "instance_id is required for an instanced challenge"})
			return
		}
		instance, err := cache.GetInstance(request.InstanceID)
		if err != nil || instance == nil || instance.ChallengeName != challenge.Name {
			c.JSON(http.StatusNotFound, HTTPErrorResp{Error: "challenge instance not found"})
			return
		}
		containerID = instance.ContainerID
		serverName = instance.ServerDeployed
	}
	if containerID == "" {
		c.JSON(http.StatusConflict, HTTPErrorResp{Error: "challenge container is unavailable"})
		return
	}

	ctx, cancel := context.WithTimeout(c.Request.Context(), time.Duration(request.TimeoutSeconds)*time.Second)
	defer cancel()
	var result cr.ExecResult
	server, found := config.Cfg.AvailableServers[serverName]
	if !found || !server.Active {
		c.JSON(http.StatusBadGateway, HTTPErrorResp{Error: "challenge worker is unavailable"})
		return
	}
	_ = manager.LogTransaction(challenge.Name, "EXEC", c.GetHeader("Authorization"))
	if config.Cfg.UseLocalDockerDaemon(serverName) {
		result, err = cr.ExecContainer(ctx, containerID, request.Command, cr.DefaultExecOutputLimit)
	} else {
		result, err = remoteManager.ExecContainerRemote(ctx, server, containerID, request.Command, cr.DefaultExecOutputLimit)
	}
	if err != nil {
		status, message := execErrorResponse(err)
		c.JSON(status, HTTPErrorResp{Error: message})
		return
	}
	c.JSON(http.StatusOK, ExecChallengeResponse{
		Stdout: result.Stdout, Stderr: result.Stderr, ExitCode: result.ExitCode, Truncated: result.Truncated,
	})
}
