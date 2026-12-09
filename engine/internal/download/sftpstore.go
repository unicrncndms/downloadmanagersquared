package download

// The SFTP logins and trusted host keys the engine keeps: logins sealed with
// DPAPI (ADR 0005), keys trusted on first use, both in one file in the data folder.

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"downloadmanagersquared/engine/internal/atomicfile"

	"golang.org/x/crypto/ssh"
)

type SFTPStore struct {
	path string
	mu   sync.Mutex
	data sftpData
	// unreadable is why the file could not be read at open: saving would replace
	// logins and trusted host keys that are only out of reach for now.
	unreadable error
}

type sftpData struct {
	Logins   map[string]Secret `json:"logins"`   // "user@host:port"
	HostKeys map[string]string `json:"hostKeys"` // "host:port" -> base64 public key
}

// SavedLogin is what Settings lists: never the secret itself.
type SavedLogin struct {
	Host string `json:"host"` // host:port
	User string `json:"user"`
	Key  bool   `json:"key"` // a key file, not a password
}

// OpenSFTPStore reads the file at path (none yet is fine). A file that is there
// but can't be read is not "no logins": one that is not JSON is set aside as
// .broken, one that can't be read at all (a lock, a share violation) is left
// alone and the store refuses to write over it.
func OpenSFTPStore(path string) *SFTPStore {
	s := &SFTPStore{path: path, data: sftpData{Logins: map[string]Secret{}, HostKeys: map[string]string{}}}
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		var d sftpData
		if err := json.Unmarshal(b, &d); err != nil {
			log.Printf("sftp.json is not readable (%v): kept as sftp.json.broken, starting without saved logins and host keys", err)
			// Not set aside: writing now would replace what is still there to recover.
			if _, err := atomicfile.SetAside(path); err != nil {
				log.Printf("sftp.json can't be set aside (%v): the saved logins and host keys stay as they are", err)
				s.unreadable = err
			}
			break
		}
		if d.Logins != nil {
			s.data.Logins = d.Logins
		}
		if d.HostKeys != nil {
			s.data.HostKeys = d.HostKeys
		}
	case !errors.Is(err, fs.ErrNotExist):
		log.Printf("sftp.json can't be read (%v): the saved logins and host keys stay as they are", err)
		s.unreadable = err
	}
	return s
}

// canWrite is checked before the map changes, so a refused save leaves what
// Login and HostKey show as it was.
func (s *SFTPStore) canWrite() error {
	if s.unreadable != nil {
		return fmt.Errorf("the saved SFTP logins can't be read, so nothing is written over them: %w", s.unreadable)
	}
	return nil
}

func (s *SFTPStore) saveLocked() error {
	if err := s.canWrite(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s.data, "", " ")
	if err != nil {
		return err // a login that can't be sealed is never written readable
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func (s *SFTPStore) Login(host, user string) Secret {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.Logins[user+"@"+host]
}

func (s *SFTPStore) SaveLogin(host, user string, login Secret) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.canWrite(); err != nil {
		return err
	}
	s.data.Logins[user+"@"+host] = login
	return s.saveLocked()
}

func (s *SFTPStore) RemoveLogin(host, user string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.canWrite(); err != nil {
		return err
	}
	delete(s.data.Logins, user+"@"+host)
	return s.saveLocked()
}

// Logins lists the saved logins, without their secrets.
func (s *SFTPStore) Logins() []SavedLogin {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []SavedLogin{}
	for k, v := range s.data.Logins {
		if i := strings.LastIndex(k, "@"); i >= 0 {
			out = append(out, SavedLogin{Host: k[i+1:], User: k[:i], Key: strings.HasPrefix(string(v), "k")})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host+out[i].User < out[j].Host+out[j].User })
	return out
}

// HostKey is the trusted public key (wire format) of host:port, nil when none yet.
func (s *SFTPStore) HostKey(host string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := base64.StdEncoding.DecodeString(s.data.HostKeys[host])
	return b
}

// TrustedKey is a trusted host key as Settings lists it: its fingerprint, never the key.
type TrustedKey struct {
	Host        string `json:"host"` // host:port
	Fingerprint string `json:"fingerprint"`
}

// HostKeys lists the trusted host keys.
func (s *SFTPStore) HostKeys() []TrustedKey {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []TrustedKey{}
	for h, k := range s.data.HostKeys {
		b, _ := base64.StdEncoding.DecodeString(k)
		pk, err := ssh.ParsePublicKey(b)
		if err != nil {
			pk = nil
		}
		out = append(out, TrustedKey{Host: h, Fingerprint: fingerprint(pk)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	return out
}

// ForgetHostKey removes the trusted key of host:port: the next link asks again.
func (s *SFTPStore) ForgetHostKey(host string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.canWrite(); err != nil {
		return err
	}
	delete(s.data.HostKeys, host)
	return s.saveLocked()
}

func (s *SFTPStore) TrustHostKey(host string, key []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.canWrite(); err != nil {
		return err
	}
	s.data.HostKeys[host] = base64.StdEncoding.EncodeToString(key)
	return s.saveLocked()
}
