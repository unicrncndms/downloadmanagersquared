package engine

import (
	"log"

	"golang.org/x/sys/windows"
)

// ownerOnly gives dir a protected DACL: full control for the current user and
// SYSTEM, inherited by everything in it, nothing from the parent (such as a
// profile folder others can read). A folder already protected is left as it is,
// so the tree is walked once, not at every start.
func ownerOnly(dir string) {
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		log.Printf("reading the data folder's access: %v", err)
		return
	}
	if ctl, _, err := sd.Control(); err == nil && ctl&windows.SE_DACL_PROTECTED != 0 {
		return
	}
	tok := windows.GetCurrentProcessToken()
	u, err := tok.GetTokenUser()
	if err != nil {
		log.Printf("setting the data folder owner-only: %v", err)
		return
	}
	want, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + u.User.Sid.String() + ")(A;OICI;FA;;;SY)")
	if err != nil {
		log.Printf("setting the data folder owner-only: %v", err)
		return
	}
	dacl, _, err := want.DACL()
	if err == nil {
		err = windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
	}
	if err != nil {
		log.Printf("setting the data folder owner-only: %v", err)
	}
}
