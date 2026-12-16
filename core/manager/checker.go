package manager

import (
	"fmt"
	"path/filepath"

	"github.com/sdslabs/beastv4/core"
	cfg "github.com/sdslabs/beastv4/core/config"
	"github.com/sdslabs/beastv4/utils"
)

const checkerArchive = core.SAD_CHECKER_DIR + ".tar.gz"

// stageChecker keeps the checker's build context in its own archive, away from
// the challenge context that is built into the player's container.
func stageChecker(contextDir, stagingDir string, challenge cfg.Challenge) error {
	if challenge.Checker != nil {
		if err := utils.Tar(filepath.Join(contextDir, core.SAD_CHECKER_DIR), stagingDir, nil); err != nil {
			return fmt.Errorf("stage checker: %w", err)
		}
		return nil
	}
	// An ordinary challenge named "checker" owns the archive with this name.
	if filepath.Base(stagingDir) == core.SAD_CHECKER_DIR {
		return nil
	}
	return utils.RemoveFileIfExists(filepath.Join(stagingDir, checkerArchive))
}

// rejectCheckerAsset stops a challenge from publishing its checker for download.
func rejectCheckerAsset(contextDir, source, name string) error {
	checkerDir, err := filepath.EvalSymlinks(filepath.Join(contextDir, core.SAD_CHECKER_DIR))
	if err != nil {
		return fmt.Errorf("resolve checker directory: %w", err)
	}
	source, err = filepath.EvalSymlinks(source)
	if err != nil {
		return fmt.Errorf("resolve asset %q: %w", name, err)
	}
	relative, err := filepath.Rel(checkerDir, source)
	if err != nil {
		return err
	}
	if filepath.IsLocal(relative) {
		return fmt.Errorf("asset %q is part of the checker and cannot be published", name)
	}
	return nil
}
