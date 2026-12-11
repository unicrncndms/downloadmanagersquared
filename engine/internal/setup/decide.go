package setup

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"downloadmanagersquared/engine/internal/winutil"
)

// The window's decisions, apart from its drawing so they can be table-tested
// (decide_test.go). The window code only calls these.

// okStep is what the default button (Enter) does in a state of the window.
type okStep int

const (
	okNothing    okStep = iota // installing or removing: wait
	okCheckDir                 // the first page: check the folder, then install
	okRemove                   // the uninstall question: remove
	okClose                    // uninstalled: close the window
	okAddFirst                 // installed: add the extension to the first browser
	okGetFirefox               // installed, no browser for it: get Firefox
)

func okStepFor(removal, done, installing bool, browsers int) okStep {
	switch {
	case removal && done:
		return okClose
	case removal && !installing:
		return okRemove
	case done && browsers > 0:
		return okAddFirst
	case done:
		return okGetFirefox
	case installing:
		return okNothing
	}
	return okCheckDir
}

// underOwnFolder is a picked folder with the program's own folder below it,
// as installers do, unless the user picked a folder of that name.
func underOwnFolder(picked, name string) string {
	if strings.EqualFold(filepath.Base(picked), name) {
		return picked
	}
	return filepath.Join(picked, name)
}

// hello is whether the extension in the browser at exe has said hello, of
// those that did (connected). With one browser listed, any hello is its: a
// Store install says another path.
func hello(connected []string, listed int, exe string) bool {
	return len(connected) > 0 && listed == 1 || slices.ContainsFunc(connected, func(c string) bool { return strings.EqualFold(c, exe) })
}

// installingNote is what the first page says while the files are copied:
// a folder the user can't write needs Windows' administrator prompt first.
func installingNote(canWrite bool) string {
	if canWrite {
		return "Installing… Cancel is off until the files are copied."
	}
	return "Waiting for Windows… Approve its prompt to copy the files; Cancel is off until then."
}

// installFailed is what the first page says when Install failed.
func installFailed(err error) string {
	if errors.Is(err, winutil.ErrShown) {
		return "Not installed." // Install told the user why itself
	}
	return "Could not install: " + err.Error()
}

// removedText is the last uninstall page's title and line, and whether DMS²
// is still installed (ErrKept: the reason ends with what to do next).
func removedText(err error) (head, sub string, kept bool) {
	switch {
	case errors.Is(err, ErrKept):
		return "DMS² is not uninstalled", err.Error() + ".", true
	case err != nil:
		return "DMS² is uninstalled", "Not everything could be removed: " + err.Error(), false
	}
	return "DMS² is uninstalled", "Downloaded files are kept.", false
}
