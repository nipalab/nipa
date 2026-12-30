package clipath

import (
	"os"
	"os/exec"
	"path/filepath"

	"github.com/nipalab/nipa/desktop/internal/companion"
)

func linkPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "bin", companion.Name()), nil
}

func find() (State, bool) {
	if bin, err := exec.LookPath(companion.Name()); err == nil {
		return State{Status: StatusReady, Path: bin}, true
	}
	if name, err := linkPath(); err == nil && isFile(name) {
		return State{Status: StatusRelogin, Path: name}, true
	}
	return State{}, false
}

func install(target string) error {
	name, err := linkPath()
	if err != nil {
		return err
	}
	return link(target, name)
}
