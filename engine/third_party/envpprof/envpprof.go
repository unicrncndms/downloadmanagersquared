// Package envpprof replaces github.com/anacrolix/envpprof (see go.mod): the real one reads GOPPROF when the engine starts and can open a debug listener or write a profile, and the torrent library pulls it in only through a blank import in internal/testutil. This one does nothing.
package envpprof
