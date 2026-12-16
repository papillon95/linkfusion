//go:build windows

package control

import "golang.org/x/sys/windows"

// socketSDDL lets SYSTEM and Administrators do anything with the service's
// socket and signed-in (interactive) users connect to it: the window app
// runs without elevation and must reach the service. Connecting to an
// AF_UNIX socket needs write access to its file, which the folder's
// inherited permissions give only to administrators.
const socketSDDL = "D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FRFW;;;IU)"

func secureMachineSocket(path string) error {
	sd, err := windows.SecurityDescriptorFromString(socketSDDL)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}
