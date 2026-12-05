package engine

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSFTPSettingsWriteToTheCallingEngine(t *testing.T) {
	t.Parallel()
	caller := openTemp(t)
	other := openTemp(t)
	other.Shutdown()
	for _, method := range []string{"removeSftpLogin", "forgetSftpHostKey"} {
		if _, err := caller.Call(nil, method, []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(caller.dir, "sftp.json")); err != nil {
		t.Fatalf("calling engine's store was not written: %v", err)
	}
	if _, err := os.Stat(filepath.Join(other.dir, "sftp.json")); !os.IsNotExist(err) {
		t.Fatalf("shut-down engine's store was accessed: %v", err)
	}
}
