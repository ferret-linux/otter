// Package homemap lets the container user of a rootless docker or nerdctl
// container, a host sub-UID, use a home that belongs to you: by POSIX ACL
// entries, or by a FUSE layer that maps ownership.
package homemap

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/sys/unix"
)

// ErrUnsupported means the home's filesystem has no POSIX ACLs.
var ErrUnsupported = errors.New("the filesystem has no POSIX ACLs")

const (
	xattrAccess  = "system.posix_acl_access"
	xattrDefault = "system.posix_acl_default"

	aclVersion = 2

	tagUserObj  = 0x01
	tagUser     = 0x02
	tagGroupObj = 0x04
	tagGroup    = 0x08
	tagMask     = 0x10
	tagOther    = 0x20

	undefinedID = 0xffffffff

	permRWX = 7
	permRW  = 6
)

type aclEntry struct {
	tag  uint16
	perm uint16
	id   uint32
}

// GrantACL gives the container user (uid, gid) full access to dir with ACL
// entries, and default entries so that what anyone creates in it stays
// usable by both the container user and you (container root). With
// recursive, everything below dir gets rw (and x on folders and on files
// already executable), and folders get the default entries too. Links are
// never followed. An entry otter can't change is skipped and counted; the
// walk goes on. Existing ACL entries are kept.
//
// dir may also be a file, which gets its access entries, or a link, which
// is left alone: otter-init grants each entry it seeds into a home.
func GrantACL(dir string, uid, gid uint32, recursive bool) (int, error) {
	var st unix.Stat_t
	if err := unix.Lstat(dir, &st); err != nil {
		return 0, fmt.Errorf("stat %s: %w", dir, err)
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFLNK:
		return 0, nil
	case unix.S_IFDIR:
	default:
		return 0, aclRootErr(grantFile(dir, uid, gid))
	}
	if err := grantDir(dir, uid, gid); err != nil {
		return 0, aclRootErr(err)
	}
	if !recursive {
		return 0, nil
	}
	skipped := 0
	walkACL(dir, uid, gid, &skipped)
	return skipped, nil
}

// aclRootErr turns a filesystem without ACLs into ErrUnsupported.
func aclRootErr(err error) error {
	if errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOTSUP) {
		return ErrUnsupported
	}
	return err
}

// walkACL grants entries to everything below dir, counting what fails.
func walkACL(dir string, uid, gid uint32, skipped *int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		*skipped++
		return
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		switch {
		case entry.Type()&os.ModeSymlink != 0:
			continue
		case entry.IsDir():
			if err := grantDir(path, uid, gid); err != nil {
				*skipped++
				continue
			}
			walkACL(path, uid, gid, skipped)
		default:
			if err := grantFile(path, uid, gid); err != nil {
				*skipped++
			}
		}
	}
}

// grantDir sets the access and default entries of a folder.
func grantDir(path string, uid, gid uint32) error {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	named := []aclEntry{{tagUser, permRWX, uid}, {tagGroup, permRWX, gid}}
	if err := updateACL(path, xattrAccess, st.Mode, named); err != nil {
		return err
	}
	defaults := []aclEntry{named[0], named[1], {tagUser, permRWX, 0}, {tagGroup, permRWX, 0}}
	return updateACL(path, xattrDefault, st.Mode, defaults)
}

// grantFile sets the access entries of anything that isn't a folder.
func grantFile(path string, uid, gid uint32) error {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}
	perm := uint16(permRW)
	if st.Mode&0o111 != 0 {
		perm = permRWX
	}
	return updateACL(path, xattrAccess, st.Mode, []aclEntry{{tagUser, perm, uid}, {tagGroup, perm, gid}})
}

// updateACL adds or replaces the named entries in one of path's ACLs and
// recomputes its mask. A missing ACL starts from the file's mode bits.
func updateACL(path, name string, mode uint32, named []aclEntry) error {
	entries, err := readACL(path, name)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		entries = []aclEntry{
			{tagUserObj, uint16(mode >> 6 & 7), undefinedID},
			{tagGroupObj, uint16(mode >> 3 & 7), undefinedID},
			{tagOther, uint16(mode & 7), undefinedID},
		}
	}
	for _, n := range named {
		i := slices.IndexFunc(entries, func(e aclEntry) bool { return e.tag == n.tag && e.id == n.id })
		if i >= 0 {
			entries[i].perm = n.perm
		} else {
			entries = append(entries, n)
		}
	}
	entries = slices.DeleteFunc(entries, func(e aclEntry) bool { return e.tag == tagMask })
	var mask uint16
	for _, e := range entries {
		if e.tag == tagGroupObj || e.tag == tagUser || e.tag == tagGroup {
			mask |= e.perm
		}
	}
	entries = append(entries, aclEntry{tagMask, mask, undefinedID})
	slices.SortFunc(entries, func(a, b aclEntry) int {
		if a.tag != b.tag {
			return int(a.tag) - int(b.tag)
		}
		switch {
		case a.id < b.id:
			return -1
		case a.id > b.id:
			return 1
		}
		return 0
	})
	if err := unix.Lsetxattr(path, name, encodeACL(entries), 0); err != nil {
		return fmt.Errorf("set %s on %s: %w", name, path, err)
	}
	return nil
}

// readACL returns one of path's ACLs, or nil if it has none.
func readACL(path, name string) ([]aclEntry, error) {
	for {
		size, err := unix.Lgetxattr(path, name, nil)
		if errors.Is(err, unix.ENODATA) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read %s of %s: %w", name, path, err)
		}
		buf := make([]byte, size)
		n, err := unix.Lgetxattr(path, name, buf)
		if errors.Is(err, unix.ERANGE) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read %s of %s: %w", name, path, err)
		}
		return decodeACL(buf[:n])
	}
}

func encodeACL(entries []aclEntry) []byte {
	buf := make([]byte, 4, 4+8*len(entries))
	binary.LittleEndian.PutUint32(buf, aclVersion)
	for _, e := range entries {
		buf = binary.LittleEndian.AppendUint16(buf, e.tag)
		buf = binary.LittleEndian.AppendUint16(buf, e.perm)
		buf = binary.LittleEndian.AppendUint32(buf, e.id)
	}
	return buf
}

func decodeACL(data []byte) ([]aclEntry, error) {
	if len(data) < 4 || (len(data)-4)%8 != 0 || binary.LittleEndian.Uint32(data) != aclVersion {
		return nil, fmt.Errorf("malformed ACL of %d bytes", len(data))
	}
	entries := make([]aclEntry, 0, (len(data)-4)/8)
	for off := 4; off < len(data); off += 8 {
		entries = append(entries, aclEntry{
			tag:  binary.LittleEndian.Uint16(data[off:]),
			perm: binary.LittleEndian.Uint16(data[off+2:]),
			id:   binary.LittleEndian.Uint32(data[off+4:]),
		})
	}
	return entries, nil
}
