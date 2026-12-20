package remoteManager

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"

	"os/exec"

	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/core/database"
	"github.com/sdslabs/beastv4/pkg/cr"
	"github.com/sdslabs/beastv4/utils"
	log "github.com/sirupsen/logrus"
)

func ValidateFileRemoteExists(server config.AvailableServer, stagedChallengePath string) error {
	output, err := RunCommandOnServer(server, fmt.Sprintf("test -e %s&&echo exists||echo not exists", stagedChallengePath))
	if err != nil {
		log.Errorf("Error while checking file existence: %s\n", err)
		return err
	}
	log.Printf("Output: %s\n", output)
	if strings.TrimSpace(output) == "exists" {
		return nil
	} else {
		return fmt.Errorf("path %s does not exist in remote server %s", stagedChallengePath, server.Host)
	}
}

// Rsync any file to other servers for chall deployment
func RsyncFileToServer(server config.AvailableServer, localFilePath, remoteFilePath string) error {
	err := utils.ValidateDirExists(localFilePath)
	if err != nil {
		return fmt.Errorf("file %s does not exist: %s", localFilePath, err)
	}
	fmt.Printf("Rsyncing %s to %s:%s\n", localFilePath, server.Host, remoteFilePath)
	cmd := exec.Command("rsync", "-avz",
		"-e", fmt.Sprintf("ssh -i %s", server.SSHKeyPath),
		localFilePath,
		fmt.Sprintf("%s@%s:%s", server.Username, server.Host, remoteFilePath))
	var out bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	err = cmd.Run()
	if err != nil {
		fmt.Println(fmt.Sprint(err) + ": " + stderr.String())
		return err
	}
	fmt.Println("Result: " + out.String())
	return nil
}

func StageChallRemote(server config.AvailableServer, challenge database.Challenge) error {
	client, err := CreateSSHClient(server)
	if err != nil {
		return fmt.Errorf("SSH connection to %s failed: %s", server.Host, err)
	}
	defer client.Close()

	stagingDirPath := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR)
	stagingRemoteDirPath := filepath.Join(core.BEAST_REMOTE_GLOBAL_DIR, core.BEAST_STAGING_DIR)
	// err = RunCommandOnServer(server, fmt.Sprintf("mkdir -p %s/%s", remoteStagingDir, challenge.Name))
	// if err != nil {
	// 	return fmt.Errorf("failed to create directory: %s", err)
	// }

	// Rsync the challenge files to the server
	err = RsyncFileToServer(server, fmt.Sprintf("%s/%s", stagingDirPath, challenge.Name), stagingRemoteDirPath)
	if err != nil {
		return fmt.Errorf("failed to rsync challenge files: %s", err)
	}

	return nil
}

// BuildImageFromTarContextRemote builds a Docker image from the tar context on the remote server.
func BuildImageFromTarContextRemote(challengeName string, imageTag string, stagedDir string, dockerCtxFile string, server config.AvailableServer, noCache bool) ([]byte, string, error) {
	remoteExtractPath := filepath.Join(core.BEAST_REMOTE_GLOBAL_DIR, core.BEAST_STAGING_DIR, challengeName, challengeName)
	_, err := RunCommandOnServer(server, fmt.Sprintf("mkdir -p %s && tar -xf %s -C %s", remoteExtractPath, stagedDir, remoteExtractPath))
	if err != nil {
		return []byte{}, "", fmt.Errorf("failed to extract tar: %s", err)
	}
	projectName := utils.ProjectNameNotInstanced(challengeName)
	extraArgs := ""
	if dockerCtxFile != "" {
		extraArgs += fmt.Sprintf(" -f '%s'", strings.ReplaceAll(dockerCtxFile, "'", `'\''`))
	}
	if noCache {
		extraArgs += " --no-cache"
	}
	dockerBuildCmd := fmt.Sprintf("cd %s && docker build%s -t %s "+
		"--label beast.challenge=%s "+
		"--label com.sdslabs.beast.project=%s "+
		"--label com.docker.compose.project=%s .",
		remoteExtractPath, extraArgs, imageTag, challengeName, projectName, projectName)
	output, err := RunCommandOnServer(server, dockerBuildCmd)
	if err != nil {
		return []byte{}, "", fmt.Errorf("failed to build docker image: %s\nOutput: %s", err, output)
	}
	getImageIDCmd := fmt.Sprintf("docker image inspect --format '{{.Id}}' -- '%s'", strings.ReplaceAll(imageTag, "'", `'\''`))
	imageID, err := RunCommandOnServer(server, getImageIDCmd)
	if err != nil {
		return []byte(output), "", fmt.Errorf("retrieve Docker image ID: %w", err)
	}
	id, err := cr.NormalizeImageID(imageID)
	return []byte(output), id, err
}

func workerStage(name string) string {
	return filepath.Join(strings.TrimPrefix(core.BEAST_REMOTE_GLOBAL_DIR, "~/"), core.BEAST_STAGING_DIR, name)
}

func BuildImagesFromComposeRemote(challengeName, composeFile string, server config.AvailableServer, noCache bool) ([]byte, error) {
	if err := utils.ValidateChallengeName(challengeName); err != nil {
		return nil, err
	}
	remoteExtractPath := filepath.Join(workerStage(challengeName), challengeName)
	archive := filepath.Join(workerStage(challengeName), challengeName+".tar.gz")
	_, err := RunCommandOnServer(server, fmt.Sprintf("rm -rf -- '%[1]s' && mkdir -p '%[1]s' && tar --no-same-owner --no-same-permissions -xf '%[2]s' -C '%[1]s'", remoteExtractPath, archive))
	if err != nil {
		return []byte{}, fmt.Errorf("failed to extract tar: %s", err)
	}
	cmdBase := "docker compose -f " + shellQuote(composeFile) + " build"
	if noCache {
		cmdBase += " --no-cache"
	}
	// Note: docker compose build does not support --label flag
	// Labels are automatically added to containers during 'docker compose up -p <project>'
	dockerComposeBuildCmd := fmt.Sprintf("cd %s && %s", remoteExtractPath, cmdBase)

	// Execute the command on the remote server
	output, err := RunCommandOnServer(server, dockerComposeBuildCmd)
	if err != nil {
		return []byte(output), fmt.Errorf("failed to build docker compose images remotely: %s\nOutput: %s", err, output)
	}

	return []byte(output), nil
}
