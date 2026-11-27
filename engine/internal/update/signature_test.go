package update

import "testing"

// Decision 11 (threat-model-decisions.md): release checksums are signed with a
// key built into the engine. Nothing is signed yet, so the tests the signing
// needs wait here, skipped, until it lands (feature ticket
// st-29-release-checksum-signing.md). Each name is a case the signing must
// refuse.
func TestReleaseSignature(t *testing.T) {
	for _, c := range []string{
		"a valid digest and no signature file is refused",
		"a signature by another key is refused",
		"a valid signature over another version's checksums (replay) is refused: the signed text carries the tag and the asset name",
		"a signature file served from another host is refused",
		"a truncated or base64-garbage signature is refused",
		"an update.json naming a signed older version is refused",
		"the public key is built from a reviewed file, not from the release it verifies, and CI fails a build without it",
	} {
		t.Run(c, func(t *testing.T) {
			t.Skip("feature: release checksum signing is not built, see st-29-release-checksum-signing.md")
		})
	}
}

// The daily check has no off switch yet (fix ticket audit-2026-11-27-security/13).
func TestAnOffSwitchStopsTheDailyCheck(t *testing.T) {
	t.Skip("feature: no setting turns the daily update check off, see st-29-update-check-off-switch.md")
}

// The folder holding the downloaded exe is the user's to write: the digest of
// the exe should be checked again right before StartDetached.
func TestTheExeIsCheckedAgainBeforeItStarts(t *testing.T) {
	t.Skip("bug: Download hashes the zip, not the extracted exe, and downloadAndStart starts it without a second check, see st-29-update-exe-recheck.md")
}
