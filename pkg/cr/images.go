package cr

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/filters"
	"github.com/sdslabs/beastv4/core"
	"github.com/sdslabs/beastv4/utils"

	log "github.com/sirupsen/logrus"
	"golang.org/x/net/context"
)

func RemoveImage(imageId string) error {
	cli, err := newDockerClient()
	if err != nil {
		return err
	}

	_, err = cli.ImageRemove(context.Background(), imageId, types.ImageRemoveOptions{
		Force:         false,
		PruneChildren: true,
	})

	return err
}

func CheckIfImageExists(imageId string) (bool, error) {
	ctx := context.Background()
	cli, err := newDockerClient()
	if err != nil {
		return false, err
	}

	inspectVal, _, err := cli.ImageInspectWithRaw(ctx, imageId)
	if err != nil {
		return false, err
	}

	if inspectVal.ID != "" {
		return true, nil
	}

	return false, nil
}

func SearchImageByFilter(filterMap map[string]string) ([]types.ImageSummary, error) {
	cli, err := newDockerClient()
	if err != nil {
		return []types.ImageSummary{}, err
	}

	filterArgs := filters.NewArgs()
	for key, val := range filterMap {
		filterArgs.Add(key, val)
	}

	images, err := cli.ImageList(context.Background(), types.ImageListOptions{
		All:     false,
		Filters: filterArgs,
	})

	return images, err
}

func BuildImageFromTarContext(challengeName, challengeTag, tarContextPath, dockerCtxFile string, noCache bool) (*bytes.Buffer, string, error) {
	ctx := context.Background()
	builderContext, err := os.Open(tarContextPath)
	if err != nil {
		return nil, "", fmt.Errorf("error while opening staged file :: %s", tarContextPath)
	}
	defer builderContext.Close()

	buildOptions := types.ImageBuildOptions{
		Tags:       []string{challengeTag},
		Remove:     true,
		Dockerfile: dockerCtxFile,
		NoCache:    noCache,
		Labels: map[string]string{
			"beast.challenge":            challengeName,
			"com.sdslabs.beast.project":  utils.ProjectNameNotInstanced(challengeName),
			"com.docker.compose.project": utils.ProjectNameNotInstanced(challengeName),
		},
	}

	dockerClient, err := newDockerClient()
	if err != nil {
		return nil, "", fmt.Errorf("error while creating a docker client for beast: %s", err)
	}

	log.Debug("Image build in process")
	imageBuildResp, err := dockerClient.ImageBuild(ctx, builderContext, buildOptions)
	if err != nil {
		return nil, "", fmt.Errorf("an error while build image for challenge %s :: %s", challengeName, err)
	}
	defer imageBuildResp.Body.Close()

	buf := new(bytes.Buffer)
	const limit = 4 << 20
	if n, err := io.Copy(buf, io.LimitReader(imageBuildResp.Body, limit+1)); err != nil {
		return buf, "", fmt.Errorf("read Docker build output: %w", err)
	} else if n > limit {
		return buf, "", fmt.Errorf("Docker build output exceeds 4 MiB")
	}
	if err := checkBuildStream(buf.Bytes()); err != nil {
		return buf, "", fmt.Errorf("image build failed: %w", err)
	}

	images, err := SearchImageByFilter(map[string]string{"reference": fmt.Sprintf("%s:latest", challengeTag)})
	if err != nil {
		return buf, "", fmt.Errorf("find built image: %w", err)
	}
	if len(images) > 0 {
		id, err := NormalizeImageID(images[0].ID)
		return buf, id, err
	}

	return buf, "", fmt.Errorf("Docker build produced no image for %s", challengeTag)
}

// TODO: find a better way to build images from docker-compose instead of cmd running
func BuildImagesFromCompose(challengeName, challengeTag, stagedPath, ComposeFile string, noCache bool) (*bytes.Buffer, error) {
	extractPath := filepath.Join(core.BEAST_GLOBAL_DIR, core.BEAST_STAGING_DIR, challengeName, challengeName)

	if err := os.RemoveAll(extractPath); err != nil {
		return nil, fmt.Errorf("clear previous build context: %w", err)
	}
	if err := utils.ExtractTarGzip(stagedPath, extractPath); err != nil {
		return nil, fmt.Errorf("extract Compose context: %w", err)
	}

	cmdArgs := []string{"compose"}
	if ComposeFile != "" {
		cmdArgs = append(cmdArgs, "-f", ComposeFile)
	}
	cmdArgs = append(cmdArgs, "build")
	if noCache {
		cmdArgs = append(cmdArgs, "--no-cache")
	}
	// Note: docker compose build does not support --label flag
	// Labels are automatically added to containers during 'docker compose up -p <project>'
	log.Debugf("Building image for challenge %s with tag %s", challengeName, challengeTag)
	log.Debugf("Running the command: docker %v", cmdArgs)

	cmd := newDockerCmd(cmdArgs...)
	cmd.Dir = extractPath
	var outBuffer bytes.Buffer
	cmd.Stdout = &outBuffer
	cmd.Stderr = &outBuffer

	if err := cmd.Run(); err != nil {
		return &outBuffer, fmt.Errorf("error while building image for challenge %s with tag %s: %v", challengeName, challengeTag, err)
	}
	return &outBuffer, nil
}
