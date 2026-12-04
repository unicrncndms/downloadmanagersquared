package install

import (
	"golang.org/x/sys/windows/registry"
	"testing"
)

func TestAssociationsRegisterCandidatesAndRemoveOnlyThoseStillOurs(t *testing.T) {
	l := testLayout(t)
	if err := l.Install(release(t, "v1"), "1.2.0", nil); err != nil {
		t.Fatal(err)
	}
	torrentKey := l.ClassesKey + `\` + torrentProgID
	magnetKey := l.ClassesKey + `\` + magnetProgID
	openWith := l.ClassesKey + torrentOpenWith
	caps := l.capabilitiesKey()
	want := `"` + l.Engine() + `" --open "%1"`
	for _, k := range []string{torrentKey, magnetKey} {
		if got := value(t, k+openCommand, ""); got != want {
			t.Errorf("%s command = %q", k, got)
		}
	}
	if got := value(t, torrentKey+`\Application`, "ApplicationName"); got != "DMS²" {
		t.Fatalf("Open with name = %q", got)
	}
	if got := value(t, caps+`\UrlAssociations`, "magnet"); got != magnetProgID {
		t.Fatalf("magnet candidate = %q", got)
	}
	if got := value(t, l.RegisteredAppsKey, Name); got != caps {
		t.Fatalf("Default apps candidate = %q", got)
	}
	if !hasValue(t, openWith, torrentProgID) || !hasValue(t, magnetKey, "URL Protocol") {
		t.Fatal("missing Open with candidate or URL Protocol flag")
	}
	if hasValue(t, l.ClassesKey+`\.torrent`, "") || hasValue(t, l.ClassesKey+`\magnet`+openCommand, "") {
		t.Fatal("install set a default")
	}

	if err := setValue(openWith, "Other.Torrent", ""); err != nil {
		t.Fatal(err)
	}
	const other = `"C:\other\engine.exe" --open "%1"`
	if err := setValue(magnetKey+openCommand, "", other); err != nil {
		t.Fatal(err)
	}
	if err := l.Unregister(); err != nil {
		t.Fatal(err)
	}
	if hasValue(t, openWith, torrentProgID) || hasValue(t, torrentKey+openCommand, "") || hasValue(t, caps+`\FileAssociations`, ".torrent") {
		t.Error("DMS² torrent registration survived uninstall")
	}
	if !hasValue(t, openWith, "Other.Torrent") || value(t, magnetKey+openCommand, "") != other ||
		value(t, l.RegisteredAppsKey, Name) != caps {
		t.Fatal("another app's registration was removed")
	}
}

func hasValue(t *testing.T, path, name string) bool {
	t.Helper()
	k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue(name)
	return err == nil
}
