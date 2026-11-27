package engine

import (
	"net/url"
	"strings"
)

// FolderRule saves downloads of one kind in a folder of their own: Match is a
// file extension (".iso") or a site (a host name, with its sub-domains).
type FolderRule struct {
	Match string `json:"match"`
	Dir   string `json:"dir"`
}

// cleanFolderRules drops rules with no match or no absolute folder, and
// lower-cases and trims what is left. The order stays: the first rule that fits wins.
func cleanFolderRules(in []FolderRule) []FolderRule {
	out := []FolderRule{}
	for _, r := range in {
		m := strings.ToLower(strings.TrimSpace(r.Match))
		if strings.HasPrefix(m, "*.") {
			m = m[1:]
		}
		if strings.HasPrefix(m, ".") {
			m = "." + strings.Trim(m, ".")
		} else if h := cleanHosts([]string{m}); len(h) == 1 {
			m = h[0]
		} else {
			m = ""
		}
		dir, err := cleanDir(r.Dir)
		if m == "" || m == "." || err != nil || dir == "" {
			continue
		}
		out = append(out, FolderRule{Match: m, Dir: dir})
	}
	return out
}

// ruleDir is the folder the first rule that fits a download of file name from
// link and landing page names, "" when none does.
func (s Settings) ruleDir(link, page, name string) string {
	lname := strings.ToLower(name)
	siteFits := func(site string) bool {
		for _, u := range []string{link, page} {
			if p, err := url.Parse(u); err == nil {
				if h := strings.ToLower(p.Hostname()); h == site || strings.HasSuffix(h, "."+site) {
					return true
				}
			}
		}
		return false
	}
	for _, r := range s.FolderRules {
		if strings.HasPrefix(r.Match, ".") {
			// A rule with two or more dots may also be a site: "*.example.com" is kept as ".example.com".
			// A one-dot rule (".zip") is never a site, so a ".zip" site keeps its files out of the folder.
			if name != "" && strings.HasSuffix(lname, r.Match) ||
				strings.Count(r.Match, ".") >= 2 && siteFits(r.Match[1:]) {
				return r.Dir
			}
			continue
		}
		if siteFits(r.Match) {
			return r.Dir
		}
	}
	return ""
}
