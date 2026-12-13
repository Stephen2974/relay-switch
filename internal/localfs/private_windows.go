package localfs

import (
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func isLink(info os.FileInfo) bool {
	attr, ok := info.Sys().(*syscall.Win32FileAttributeData)
	return !ok || attr.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func safeDir(info os.FileInfo) bool {
	return info.IsDir() && !isLink(info)
}

func singleFile(f *os.File, info os.FileInfo) bool {
	var attrs windows.ByHandleFileInformation
	err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &attrs)
	runtime.KeepAlive(f)
	return err == nil && attrs.NumberOfLinks == 1 && info.Mode().IsRegular() && !isLink(info)
}

func openRead(dir *os.Root, name string) (*os.File, error) {
	return dir.Open(name)
}

func mkdirPrivate(dir *os.Root, name string) error {
	f, err := createPrivate(dir, name, true)
	if err != nil {
		return err
	}
	return f.Close()
}

func newPrivateFile(dir *os.Root, name string) (*os.File, error) {
	return createPrivate(dir, name, false)
}

// Unix permission bits do not establish a Windows ACL. Create relative to a
// pinned directory, with an explicit protected DACL from the very first open.
// Only the current user receives access, even inside a broadly shared folder.
func createPrivate(dir *os.Root, name string, directory bool) (*os.File, error) {
	parent, err := dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	flags := ""
	options := uint32(windows.FILE_NON_DIRECTORY_FILE)
	if directory {
		flags = "OICI"
		options = windows.FILE_DIRECTORY_FILE
	}
	descriptor, err := windows.SecurityDescriptorFromString("D:P(A;" + flags + ";FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return nil, err
	}
	object, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{
		RootDirectory: windows.Handle(parent.Fd()), ObjectName: object,
		SecurityDescriptor: descriptor, Attributes: windows.OBJ_CASE_INSENSITIVE,
	}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var h windows.Handle
	err = windows.NtCreateFile(&h, windows.FILE_GENERIC_WRITE|windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL,
		&attrs, &windows.IO_STATUS_BLOCK{}, nil, windows.FILE_ATTRIBUTE_NORMAL, 0,
		windows.FILE_CREATE, options|windows.FILE_SYNCHRONOUS_IO_NONALERT|windows.FILE_OPEN_REPARSE_POINT, 0, 0)
	if err != nil {
		return nil, err
	}
	if !privateACL(h, user.User.Sid) {
		windows.CloseHandle(h)
		dir.Remove(name)
		return nil, errPrivate
	}
	return os.NewFile(uintptr(h), name), nil
}

// Reject filesystems that ignore security descriptors before writing data.
func privateACL(h windows.Handle, sid *windows.SID) bool {
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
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
		(*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(sid)
}
