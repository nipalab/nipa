//go:build !linux && !darwin && !windows

package clipath

import (
	"errors"
	"os/exec"

	"github.com/nipalab/nipa/desktop/internal/companion"
)

func find() (State, bool) {
	bin, err := exec.LookPath(companion.Name())
	return State{Status: StatusReady, Path: bin}, err == nil
}

func install(string) error {
	return errors.New("installing the nipa command is not supported on this system")
}
