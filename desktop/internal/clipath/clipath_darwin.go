package clipath

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"strings"

	"github.com/nipalab/nipa/desktop/internal/companion"
)

const linkName = "/usr/local/bin/nipa"

// find also looks in the usual folders: an app started from the Finder gets a
// shorter PATH than a terminal.
func find() (State, bool) {
	if bin, err := exec.LookPath(companion.Name()); err == nil {
		return State{Status: StatusReady, Path: bin}, true
	}
	for _, name := range []string{linkName, "/opt/homebrew/bin/nipa"} {
		if isFile(name) {
			return State{Status: StatusReady, Path: name}, true
		}
	}
	return State{}, false
}

func install(target string) error {
	if temporary(target) {
		return errors.New("move Nipa to the Applications folder and open it from there first")
	}
	err := link(target, linkName)
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	// The folder belongs to root, so macOS asks for an administrator password.
	var stderr bytes.Buffer
	cmd := exec.Command("/usr/bin/osascript", "-e", adminScript(target, linkName))
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if strings.Contains(stderr.String(), "-128") {
			return ErrCancelled
		}
		return fmt.Errorf("could not create %s: %s", linkName, strings.TrimSpace(stderr.String()))
	}
	return nil
}
