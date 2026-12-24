package api

import (
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/core/cache"
	"github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	"github.com/sdslabs/beastv4/core/manager"
	coreUtils "github.com/sdslabs/beastv4/core/utils"
	log "github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

// runChallengeChecker is replaced in tests.
var runChallengeChecker = manager.RunChallengeChecker

type checkKey struct{ userID, challengeID uint }

// activeChecks holds only the checks that are running now.
var activeChecks sync.Map

// acquireCheck reserves the only check slot for a user and challenge.
func acquireCheck(userID, challengeID uint) (release func(), ok bool) {
	key := checkKey{userID, challengeID}
	if _, running := activeChecks.LoadOrStore(key, struct{}{}); running {
		return nil, false
	}
	return func() { activeChecks.Delete(key) }, true
}

// refundCheckAttempt returns the attempt taken by a check that could not run,
// so that a Beast failure does not count against the player's attempt limit.
func refundCheckAttempt(userID, challengeID uint) error {
	return database.Db.Model(&database.UserChallenges{}).
		Where("user_id = ? AND challenge_id = ? AND NOT solved AND tries > 0", userID, challengeID).
		UpdateColumn("tries", gorm.Expr("tries - 1")).Error
}

// Runs a challenge's checker against the player's instance and awards the solve if it passes.
// @Summary Checks whether the player's instance solves the challenge
// @Description Runs the challenge's checker against an instance owned by the authenticated user. Responds after the checker finishes.
// @Tags Submit
// @Accept x-www-form-urlencoded,mpfd
// @Produce json
// @Param chall_id formData string true "ID of the challenge"
// @Param instance_id formData string true "ID of the user's instance of the challenge"
// @Security ApiKeyAuth
// @Success 200 {object} api.FlagSubmitResp
// @Failure 400 {object} api.HTTPErrorResp
// @Failure 401 {object} api.HTTPPlainResp
// @Failure 403 {object} api.HTTPErrorResp
// @Failure 404 {object} api.HTTPErrorResp
// @Failure 409 {object} api.HTTPErrorResp
// @Failure 500 {object} api.HTTPErrorResp
// @Router /api/check/challenge [post]
func checkChallengeHandler(c *gin.Context) {
	now := time.Now()

	err, state := coreUtils.CheckTime()
	if err != nil {
		c.JSON(http.StatusBadRequest, HTTPErrorResp{Error: err.Error()})
		return
	}
	switch state {
	case 0:
		c.JSON(http.StatusBadRequest, HTTPErrorResp{Error: "Competition is yet to start"})
		return
	case 1:
	default:
		c.JSON(http.StatusBadRequest, HTTPErrorResp{Error: "Competition has ended"})
		return
	}

	user := c.MustGet("authenticatedUser").(database.User)
	challID, err := strconv.ParseUint(c.PostForm("chall_id"), 10, 32)
	if err != nil || challID == 0 {
		c.JSON(http.StatusBadRequest, HTTPErrorResp{Error: "A valid challenge id is required."})
		return
	}
	instanceID := c.PostForm("instance_id")
	if instanceID == "" {
		c.JSON(http.StatusBadRequest, HTTPErrorResp{Error: "Instance id is required."})
		return
	}

	challenges, err := database.QueryChallengeEntries("id", strconv.FormatUint(challID, 10))
	if err != nil {
		c.JSON(http.StatusInternalServerError, HTTPErrorResp{Error: "DATABASE ERROR while processing the request."})
		return
	}
	if len(challenges) == 0 {
		c.JSON(http.StatusNotFound, HTTPErrorResp{Error: "Challenge not found."})
		return
	}
	challenge := challenges[0]
	if challenge.Status != core.DEPLOY_STATUS["deployed"] {
		c.JSON(http.StatusOK, FlagSubmitResp{Message: "Challenge is unavailable"})
		return
	}
	if challenge.CheckerImageId == "" {
		c.JSON(http.StatusBadRequest, HTTPErrorResp{Error: "This challenge has no checker."})
		return
	}
	if challenge.PreReqs != "" {
		met, err := database.CheckPreReqsStatus(challenge, user.ID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, HTTPErrorResp{Error: "DATABASE ERROR while processing the request."})
			return
		}
		if !met {
			c.JSON(http.StatusOK, FlagSubmitResp{Message: "You have not solved the prerequisites of this challenge."})
			return
		}
	}

	release, ok := acquireCheck(user.ID, challenge.ID)
	if !ok {
		c.JSON(http.StatusConflict, HTTPErrorResp{Error: "A check for this challenge is already running."})
		return
	}
	defer release()

	instance, err := cache.GetInstance(instanceID)
	if errors.Is(err, redis.Nil) {
		c.JSON(http.StatusNotFound, HTTPErrorResp{Error: "Instance not found."})
		return
	}
	if err != nil {
		log.Errorf("read instance %q for a check: %v", instanceID, err)
		c.JSON(http.StatusInternalServerError, HTTPErrorResp{Error: "CACHE ERROR while processing the request."})
		return
	}
	if instance.UserID != strconv.FormatUint(uint64(user.ID), 10) {
		c.JSON(http.StatusForbidden, HTTPErrorResp{Error: "This instance does not belong to you."})
		return
	}
	if instance.ChallengeName != challenge.Name {
		c.JSON(http.StatusBadRequest, HTTPErrorResp{Error: "This instance belongs to another challenge."})
		return
	}

	attempt, err := database.ReserveSubmissionAttempt(user.ID, challenge.ID, challenge.MaxAttemptLimit, "", now)
	if err != nil {
		c.JSON(http.StatusInternalServerError, HTTPErrorResp{Error: "DATABASE ERROR while processing the request."})
		return
	}
	switch attempt.Status {
	case database.SubmissionAttemptAlreadySolved:
		c.JSON(http.StatusOK, FlagSubmitResp{Message: "Challenge has already been solved."})
		return
	case database.SubmissionAttemptMaxAttempts:
		c.JSON(http.StatusOK, FlagSubmitResp{Message: "You have reached the maximum number of tries for this challenge."})
		return
	}

	result, err := runChallengeChecker(&challenge, instance)
	if err != nil {
		log.Errorf("checker for challenge %s did not complete on instance %s: %v", challenge.Name, instance.InstanceID, err)
		if err := refundCheckAttempt(user.ID, challenge.ID); err != nil {
			log.Errorf("refund check attempt of user %d on challenge %s: %v", user.ID, challenge.Name, err)
		}
		if errors.Is(err, manager.ErrCheckInterrupted) {
			c.JSON(http.StatusConflict, HTTPErrorResp{Error: "Your instance was stopped during the check, so the check does not count as an attempt."})
			return
		}
		c.JSON(http.StatusInternalServerError, HTTPErrorResp{Error: "The check could not be run, please contact the organizers."})
		return
	}
	if result.ExitCode != 0 {
		// The output can reveal the solution, so only the log gets it. It is
		// influenced by the player: quote it to keep it on one line.
		log.Infof("check failed for challenge %s, instance %s, exit code %d: stdout %q, stderr %q",
			challenge.Name, instance.InstanceID, result.ExitCode, result.Stdout, result.Stderr)
		c.JSON(http.StatusOK, FlagSubmitResp{Message: "Your instance does not solve the challenge yet."})
		return
	}

	dynamic := config.Cfg.CompetitionInfo.DynamicScore
	won, err := database.AwardSolve(user.ID, challenge.ID, "", dynamic, now)
	if err != nil {
		c.JSON(http.StatusInternalServerError, HTTPErrorResp{Error: "DATABASE ERROR while processing the request."})
		return
	}
	if !won {
		c.JSON(http.StatusOK, FlagSubmitResp{Message: "Challenge has already been solved."})
		return
	}
	if dynamic {
		notifyDynamicScoreWorker()
	}
	markLeaderboardCachesStale()

	c.JSON(http.StatusOK, FlagSubmitResp{Message: "Your solution has been verified", Success: true})
}
