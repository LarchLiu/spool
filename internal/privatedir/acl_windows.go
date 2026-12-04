// Package privatedir creates and verifies private Windows filesystem entries.
package privatedir

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var ErrNotPrivate = errors.New("unsafe owner, ACL or Windows file type")

type principals struct {
	user, system, administrators *windows.SID
}

var privatePrincipals = sync.OnceValues(func() (principals, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return principals{}, err
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return principals{}, err
	}
	administrators, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return principals{}, err
	}
	return principals{user.User.Sid, system, administrators}, nil
})

func privateDescriptor(dir bool) (*windows.SECURITY_DESCRIPTOR, error) {
	principals, err := privatePrincipals()
	if err != nil {
		return nil, err
	}
	sid := principals.user.String()
	flags := ""
	if dir {
		flags = "OICI"
	}
	return windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;" + flags + ";FA;;;" + sid + ")(A;" + flags + ";FA;;;SY)")
}

// OpenDirectory creates a protected directory and opens it without following the
// final reparse point or sharing delete access. The caller must close the handle.
// Its parent must already exist.
func OpenDirectory(path string, legacy bool) (*os.File, error) {
	// Preserve support for long custom data roots just as os.OpenRoot does.
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(absolute, `\\?\`) && !strings.HasPrefix(absolute, `\\.\`) {
		if strings.HasPrefix(absolute, `\\`) {
			absolute = `\\?\UNC\` + absolute[2:]
		} else {
			absolute = `\\?\` + absolute
		}
	}
	name, err := windows.UTF16PtrFromString(absolute)
	if err != nil {
		return nil, err
	}
	open := func() (windows.Handle, error) {
		return windows.CreateFile(name, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	}
	h, err := open()
	if errors.Is(err, os.ErrNotExist) {
		sd, sdErr := privateDescriptor(true)
		if sdErr != nil {
			return nil, sdErr
		}
		attrs := windows.SecurityAttributes{SecurityDescriptor: sd}
		attrs.Length = uint32(unsafe.Sizeof(attrs))
		createErr := windows.CreateDirectory(name, &attrs)
		if createErr != nil && !errors.Is(createErr, os.ErrExist) {
			return nil, createErr
		}
		legacy = legacy && createErr != nil
		h, err = open()
	}
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(h), path)
	if err := Check(file, true, legacy); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// CreateAt creates a new object in an already opened directory, with a
// protected DACL from the instant it becomes visible. It never opens an
// existing object or follows a reparse point.
func CreateAt(parent *os.File, name string, dir bool) (*os.File, error) {
	if !filepath.IsLocal(name) || name == "." || name != filepath.Base(name) {
		return nil, os.ErrInvalid
	}
	leaf, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	sd, err := privateDescriptor(dir)
	if err != nil {
		return nil, err
	}
	attrs := windows.OBJECT_ATTRIBUTES{
		RootDirectory:      windows.Handle(parent.Fd()),
		ObjectName:         leaf,
		Attributes:         windows.OBJ_CASE_INSENSITIVE,
		SecurityDescriptor: sd,
	}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	access := uint32(windows.FILE_GENERIC_READ | windows.FILE_GENERIC_WRITE)
	options := uint32(windows.FILE_SYNCHRONOUS_IO_NONALERT | windows.FILE_OPEN_REPARSE_POINT)
	if dir {
		access = windows.FILE_GENERIC_READ
		options |= windows.FILE_DIRECTORY_FILE
	} else {
		options |= windows.FILE_NON_DIRECTORY_FILE
	}
	var h windows.Handle
	err = windows.NtCreateFile(&h, access, &attrs, &windows.IO_STATUS_BLOCK{}, nil,
		windows.FILE_ATTRIBUTE_NORMAL, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.FILE_CREATE, options, 0, 0)
	runtime.KeepAlive(parent)
	if status, ok := err.(windows.NTStatus); ok {
		if status == windows.STATUS_OBJECT_NAME_COLLISION {
			return nil, os.ErrExist
		}
		return nil, status.Errno()
	}
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(h), filepath.Join(parent.Name(), name))
	if err := Check(file, dir, false); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// Check validates the actual open object before it is used. Legacy entries may
// inherit their DACL and grant access to local Administrators (who can take
// ownership anyway). The strict policy is used for newly created entries and
// the notes working directory, where future children need safe inheritance.
func Check(file *os.File, dir, legacy bool) error {
	defer runtime.KeepAlive(file)
	principals, err := privatePrincipals()
	if err != nil {
		return err
	}
	h := windows.Handle(file.Fd())
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	if (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != dir ||
		info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (!dir && info.NumberOfLinks != 1) {
		return ErrNotPrivate
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	control, _, err := sd.Control()
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	acl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if (!legacy && control&windows.SE_DACL_PROTECTED == 0) || acl == nil || owner == nil {
		return ErrNotPrivate
	}
	if !principals.user.Equals(owner) && !(legacy && (principals.system.Equals(owner) || principals.administrators.Equals(owner))) {
		return ErrNotPrivate
	}
	hasOwnerGrant := false
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return err
		}
		if ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE && legacy {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return ErrNotPrivate
		}
		flags := ace.Header.AceFlags
		// Inherit-only grants do not apply to this object. In legacy mode we
		// check each child separately and protect all new objects on creation.
		if legacy && (flags&windows.INHERIT_ONLY_ACE != 0 || ace.Mask == 0) {
			continue
		}
		trustee := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if principals.user.Equals(trustee) {
			const inherit = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
			if ace.Mask != 0 && flags&windows.INHERIT_ONLY_ACE == 0 && (legacy || !dir || flags&(inherit|windows.NO_PROPAGATE_INHERIT_ACE) == inherit) {
				hasOwnerGrant = true
			}
		} else if !(principals.system.Equals(trustee) || (legacy && principals.administrators.Equals(trustee))) {
			return ErrNotPrivate
		}
	}
	if !hasOwnerGrant {
		return ErrNotPrivate
	}
	return nil
}
