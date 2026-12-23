//go:build race

package torrent

import "time"

// The race detector slows the many-files test to about 15 s on a CI runner.
func init() { manyFilesLimit = time.Minute }
