package clipath

import (
	"errors"
	"os/exec"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/nipalab/nipa/desktop/internal/companion"
)

const (
	envKey          = "Environment"
	pathValue       = "Path"
	hwndBroadcast   = 0xffff
	wmSettingChange = 0x001a
	smtoAbortIfHung = 0x0002
)

// find also reads the user's stored PATH: this process keeps the one it was
// started with, new terminals get the stored one.
func find() (State, bool) {
	if bin, err := exec.LookPath(companion.Name()); err == nil {
		return State{Status: StatusReady, Path: bin}, true
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, envKey, registry.QUERY_VALUE)
	if err != nil {
		return State{}, false
	}
	defer key.Close()
	list, _, err := key.GetStringValue(pathValue)
	if err != nil {
		return State{}, false
	}
	if expanded, err := registry.ExpandString(list); err == nil {
		list = expanded
	}
	for _, dir := range splitList(list) {
		if name := filepath.Join(dir, companion.Name()); isFile(name) {
			return State{Status: StatusReady, Path: name}, true
		}
	}
	return State{}, false
}

// install adds the app folder to the user's PATH. The value keeps its type, so
// entries such as %USERPROFILE%\bin still expand.
func install(target string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, envKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	list, kind, err := key.GetStringValue(pathValue)
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	next, changed := addToList(list, filepath.Dir(target))
	if !changed {
		return nil
	}
	if kind == registry.SZ {
		err = key.SetStringValue(pathValue, next)
	} else {
		err = key.SetExpandStringValue(pathValue, next)
	}
	if err != nil {
		return err
	}
	announce()
	return nil
}

// announce tells the Explorer to reload the environment, so terminals started
// from now on see the change without a new login.
func announce() {
	name, err := windows.UTF16PtrFromString(envKey)
	if err != nil {
		return
	}
	send := windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")
	_, _, _ = send.Call(hwndBroadcast, wmSettingChange, 0, uintptr(unsafe.Pointer(name)), smtoAbortIfHung, 2000, 0)
}
