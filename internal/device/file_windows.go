package device

import (
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

type operation uint8

const (
	read operation = iota
	write
	erase
)

// NT relative opens keep path traversal separate from the fixed filename.
// Never resolve a link, including one introduced between a check and open.
func openHandle(parent windows.Handle, name string, access, share, disposition, kind uint32, sd *windows.SECURITY_DESCRIPTOR) (windows.Handle, error) {
	n, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return 0, errStore
	}
	attrs := windows.OBJECT_ATTRIBUTES{
		RootDirectory: parent, ObjectName: n, SecurityDescriptor: sd,
		Attributes: windows.OBJ_DONT_REPARSE | windows.OBJ_CASE_INSENSITIVE,
	}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var h windows.Handle
	err = windows.NtCreateFile(&h, access|windows.SYNCHRONIZE|windows.FILE_READ_ATTRIBUTES, &attrs, &windows.IO_STATUS_BLOCK{},
		nil, windows.FILE_ATTRIBUTE_NORMAL, share, disposition,
		kind|windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_REPARSE_POINT, 0, 0)
	if err == windows.STATUS_OBJECT_NAME_NOT_FOUND || err == windows.STATUS_OBJECT_PATH_NOT_FOUND {
		return 0, errMissing
	}
	if err != nil {
		return 0, errStore
	}
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DEVICE) != 0 ||
		(kind == windows.FILE_NON_DIRECTORY_FILE && info.NumberOfLinks != 1) {
		windows.CloseHandle(h)
		return 0, errStore
	}
	return h, nil
}

func openFile(dir string, op operation) (windows.Handle, error) {
	dir = filepath.Clean(dir)
	vol := filepath.VolumeName(dir)
	if !filepath.IsAbs(dir) || len(vol) != 2 || vol[1] != ':' || len(dir) <= 3 || strings.Contains(dir[2:], ":") {
		return 0, errStore
	}
	root, err := windows.UTF16PtrFromString(vol + `\`)
	if err != nil || windows.GetDriveType(root) != windows.DRIVE_FIXED {
		return 0, errStore
	}
	parent, err := openHandle(0, `\??\`+dir, windows.FILE_TRAVERSE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE, nil)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(parent)
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return 0, errStore
	}
	sid := user.User.Sid
	var sd *windows.SECURITY_DESCRIPTOR
	access, mode := uint32(windows.READ_CONTROL), uint32(windows.FILE_OPEN)
	switch op {
	case read:
		access |= windows.FILE_GENERIC_READ
	case write:
		access |= windows.FILE_GENERIC_WRITE | windows.DELETE
		mode = windows.FILE_OPEN_IF
		// ACL and owner are set on creation, before any bytes are written.
		sd, err = windows.SecurityDescriptorFromString("O:" + sid.String() + "D:P(A;;FA;;;" + sid.String() + ")")
		if err != nil {
			return 0, errStore
		}
	case erase:
		access |= windows.DELETE
	}
	h, err := openHandle(parent, filename, access, 0, mode, windows.FILE_NON_DIRECTORY_FILE, sd)
	if err != nil {
		return 0, err
	}
	if !private(h, sid) {
		windows.CloseHandle(h)
		return 0, errStore
	}
	return h, nil
}

// Do not trust inherited permissions on a preexisting file, or a filesystem
// that silently ignores security descriptors.
func private(h windows.Handle, user *windows.SID) bool {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !owner.Equals(user) {
		return false
	}
	control, _, err := sd.Control()
	if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
		return false
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount != 1 {
		return false
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	return windows.GetAce(acl, 0, &ace) == nil && ace.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE &&
		(*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(user)
}
