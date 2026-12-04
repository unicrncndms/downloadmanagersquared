package install

import (
	"errors"
	"strings"

	"golang.org/x/sys/windows/registry"

	"downloadmanagersquared/engine/internal/winutil"
)

const (
	torrentProgID   = Name + ".Torrent"
	magnetProgID    = Name + ".Magnet"
	openCommand     = `\shell\open\command`
	torrentOpenWith = `\.torrent\OpenWithProgids`
)

func (l Layout) associationCommand() string {
	return `"` + l.Engine() + `" --open "%1"`
}

func (l Layout) capabilitiesKey() string {
	return l.ClassesKey + `\` + Name + `\Capabilities`
}

// Register as a candidate in Open with and Default apps. Windows manages the
// user's default, including a magnet association another app already owns.
func (l Layout) registerAssociations() error {
	if l.ClassesKey == "" {
		return nil
	}
	t := l.ClassesKey + `\` + torrentProgID
	m := l.ClassesKey + `\` + magnetProgID
	c := l.capabilitiesKey()
	cmd := l.associationCommand()
	err := errors.Join(
		setValue(t, "", "DMS² torrent"),
		setValue(t+`\Application`, "ApplicationName", "DMS²"),
		setValue(t+`\DefaultIcon`, "", `"`+l.Engine()+`",0`),
		setValue(t+openCommand, "", cmd),
		setValue(m, "", "DMS² magnet link"),
		setValue(m, "URL Protocol", ""),
		setValue(m+`\Application`, "ApplicationName", "DMS²"),
		setValue(m+openCommand, "", cmd),
		setValue(c, "ApplicationName", "DMS²"),
		setValue(c, "ApplicationDescription", "Download torrents with DMS²"),
		setValue(c+`\FileAssociations`, ".torrent", torrentProgID),
		setValue(c+`\UrlAssociations`, "magnet", magnetProgID),
	)
	if err != nil {
		return err
	}
	return errors.Join(
		setValue(l.ClassesKey+torrentOpenWith, torrentProgID, ""),
		setValue(l.RegisteredAppsKey, Name, c),
	)
}

func (l Layout) unregisterAssociations() error {
	if l.ClassesKey == "" {
		return nil
	}
	t := l.ClassesKey + `\` + torrentProgID
	m := l.ClassesKey + `\` + magnetProgID
	get := func(key, name string) string { return winutil.RegString(registry.CURRENT_USER, key, name) }
	tc, mc := get(t+openCommand, ""), get(m+openCommand, "")
	cmd := l.associationCommand()
	torrent, magnet := strings.EqualFold(tc, cmd), strings.EqualFold(mc, cmd)
	c := l.capabilitiesKey()
	files, urls := c+`\FileAssociations`, c+`\UrlAssociations`
	fileClaim, urlClaim := get(files, ".torrent"), get(urls, "magnet")
	var errs []error
	if torrent {
		errs = append(errs, deleteAssociationValue(l.ClassesKey+torrentOpenWith, torrentProgID), deleteTree(registry.CURRENT_USER, t))
		if fileClaim == torrentProgID {
			errs = append(errs, deleteAssociationValue(files, ".torrent"))
			fileClaim = ""
		}
	}
	if magnet {
		errs = append(errs, deleteTree(registry.CURRENT_USER, m))
		if urlClaim == magnetProgID {
			errs = append(errs, deleteAssociationValue(urls, "magnet"))
			urlClaim = ""
		}
	}
	if (torrent || magnet) && fileClaim == "" && urlClaim == "" && get(l.RegisteredAppsKey, Name) == c {
		errs = append(errs, deleteAssociationValue(l.RegisteredAppsKey, Name), deleteTree(registry.CURRENT_USER, c))
	}
	winutil.AssociationsChanged()
	return errors.Join(errs...)
}

func deleteAssociationValue(key, name string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, key, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer k.Close()
	err = k.DeleteValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	return err
}
