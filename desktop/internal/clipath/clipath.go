// Package clipath makes the nipa CLI shipped with the desktop app available in
// terminals, where the user and AI coding agents run it.
package clipath

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/nipalab/nipa/desktop/internal/companion"
)

const (
	// StatusReady: terminals find nipa.
	StatusReady = "ready"
	// StatusRelogin: nipa is installed in a folder that is not on the PATH of
	// this session. Most systems add it at the next login.
	StatusRelogin = "relogin"
	// StatusMissing: terminals do not find nipa, and Install can fix it.
	StatusMissing = "missing"
	// StatusUnavailable: the app carries no nipa to install.
	StatusUnavailable = "unavailable"
)

// ErrCancelled is returned when the user dismisses the permission dialog.
var ErrCancelled = errors.New("cancelled")

// State is where terminals find nipa.
type State struct {
	Status string `json:"status"`
	// Path is the nipa that was found; empty when there is none.
	Path string `json:"path"`
}

// Check looks for nipa the way a new terminal would. exe is the app binary.
func Check(exe string) State {
	if st, ok := find(); ok {
		return st
	}
	if bundled(exe) == "" {
		return State{Status: StatusUnavailable}
	}
	return State{Status: StatusMissing}
}

// Install makes the nipa next to exe available, unless terminals already find
// one, and returns the new state.
func Install(exe string) (State, error) {
	if st := Check(exe); st.Status != StatusMissing {
		if st.Status == StatusUnavailable {
			return st, errors.New("this build of the app has no nipa command to install")
		}
		return st, nil
	}
	if err := install(bundled(exe)); err != nil {
		return State{}, err
	}
	return Check(exe), nil
}

// bundled returns the CLI next to the app binary, or "".
func bundled(exe string) string {
	name := filepath.Join(filepath.Dir(exe), companion.Name())
	if isFile(name) {
		return name
	}
	return ""
}

func isFile(name string) bool {
	info, err := os.Stat(name)
	return err == nil && info.Mode().IsRegular()
}

// checkLink refuses to replace anything but a link at name.
func checkLink(name string) error {
	info, err := os.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeSymlink == 0 {
		return fmt.Errorf("%s already exists and is not a link", name)
	}
	return nil
}

func link(target, name string) error {
	if err := checkLink(name); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	if err := os.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Symlink(target, name)
}

// temporary reports whether a macOS app path is temporary: a mounted disk image,
// or the random folder macOS runs a downloaded app from. A link would break.
func temporary(target string) bool {
	return strings.HasPrefix(target, "/Volumes/") || strings.Contains(target, "/AppTranslocation/")
}

// adminScript is the AppleScript that links target at name as administrator.
func adminScript(target, name string) string {
	shell := "/bin/mkdir -p " + shellQuote(filepath.Dir(name)) + " && /bin/ln -sfn " + shellQuote(target) + " " + shellQuote(name)
	return `do shell script "` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(shell) + `" with administrator privileges`
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// addToList appends dir to a Windows PATH value unless it is already there.
func addToList(list, dir string) (string, bool) {
	for _, d := range splitList(list) {
		if strings.EqualFold(strings.TrimRight(d, `\`), strings.TrimRight(dir, `\`)) {
			return list, false
		}
	}
	list = strings.TrimRight(list, "; ")
	if list == "" {
		return dir, true
	}
	return list + ";" + dir, true
}

func splitList(list string) []string {
	var out []string
	for _, d := range strings.Split(list, ";") {
		if d = strings.Trim(strings.TrimSpace(d), `"`); d != "" {
			out = append(out, d)
		}
	}
	return out
}
