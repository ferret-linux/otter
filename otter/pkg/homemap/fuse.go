package homemap

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	"golang.org/x/sys/unix"
)

// ToView maps an owner ID on disk to the one the container sees: 0
// (container root, which is you on the host) shows as the container user,
// the container user's ID shows as root, and every other ID is unchanged.
func ToView(id, user uint32) uint32 {
	switch id {
	case 0:
		return user
	case user:
		return 0
	}
	return id
}

// ToDisk maps an owner ID set inside the container to the one stored on
// disk. The mapping is its own inverse.
func ToDisk(id, user uint32) uint32 {
	return ToView(id, user)
}

// DiskOwner returns the on-disk owner a SETATTR asks for, and which of the
// two it sets.
func DiskOwner(in *fuse.SetAttrIn, uid, gid uint32) (uint32, uint32, bool, bool) {
	u, setUID := in.GetUID()
	g, setGID := in.GetGID()
	return ToDisk(u, uid), ToDisk(g, gid), setUID, setGID
}

// mapNode is a loopback node that shows owners mapped for the container
// user (uid, gid).
type mapNode struct {
	*fs.LoopbackNode

	uid, gid uint32
}

var (
	_ fs.NodeWrapChilder = (*mapNode)(nil)
	_ fs.NodeLookuper    = (*mapNode)(nil)
	_ fs.NodeGetattrer   = (*mapNode)(nil)
	_ fs.NodeSetattrer   = (*mapNode)(nil)
	_ fs.NodeCreater     = (*mapNode)(nil)
	_ fs.NodeMkdirer     = (*mapNode)(nil)
	_ fs.NodeMknoder     = (*mapNode)(nil)
	_ fs.NodeSymlinker   = (*mapNode)(nil)
	_ fs.NodeLinker      = (*mapNode)(nil)
)

func (n *mapNode) WrapChild(_ context.Context, ops fs.InodeEmbedder) fs.InodeEmbedder {
	loopback, ok := ops.(*fs.LoopbackNode)
	if !ok {
		return ops
	}
	return &mapNode{LoopbackNode: loopback, uid: n.uid, gid: n.gid}
}

func (n *mapNode) view(attr *fuse.Attr) {
	attr.Uid = ToView(attr.Uid, n.uid)
	attr.Gid = ToView(attr.Gid, n.gid)
}

// own stores a node the caller just made as the caller's on-disk owner,
// and shows it as the caller's.
func (n *mapNode) own(ctx context.Context, name string, attr *fuse.Attr) {
	caller, ok := fuse.FromContext(ctx)
	if !ok {
		n.view(attr)
		return
	}
	path := filepath.Join(n.RootData.Path, n.Path(n.Root()), name)
	if err := syscall.Lchown(path, int(ToDisk(caller.Uid, n.uid)), int(ToDisk(caller.Gid, n.gid))); err != nil {
		n.view(attr)
		return
	}
	attr.Uid, attr.Gid = caller.Uid, caller.Gid
}

func (n *mapNode) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	child, errno := n.LoopbackNode.Lookup(ctx, name, out)
	if errno == 0 {
		n.view(&out.Attr)
	}
	return child, errno
}

func (n *mapNode) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	errno := n.LoopbackNode.Getattr(ctx, f, out)
	if errno == 0 {
		n.view(&out.Attr)
	}
	return errno
}

func (n *mapNode) Setattr(ctx context.Context, f fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	uid, gid, setUID, setGID := DiskOwner(in, n.uid, n.gid)
	if setUID || setGID {
		diskUID, diskGID := -1, -1
		if setUID {
			diskUID = int(uid)
		}
		if setGID {
			diskGID = int(gid)
		}
		path := filepath.Join(n.RootData.Path, n.Path(n.Root()))
		if err := syscall.Lchown(path, diskUID, diskGID); err != nil {
			return fs.ToErrno(err)
		}
		rest := *in
		rest.Valid &^= fuse.FATTR_UID | fuse.FATTR_GID
		in = &rest
	}
	errno := n.LoopbackNode.Setattr(ctx, f, in, out)
	if errno == 0 {
		n.view(&out.Attr)
	}
	return errno
}

func (n *mapNode) Create(
	ctx context.Context, name string, flags, mode uint32, out *fuse.EntryOut,
) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	child, fh, fuseFlags, errno := n.LoopbackNode.Create(ctx, name, flags, mode, out)
	if errno == 0 {
		n.own(ctx, name, &out.Attr)
	}
	return child, fh, fuseFlags, errno
}

func (n *mapNode) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	child, errno := n.LoopbackNode.Mkdir(ctx, name, mode, out)
	if errno == 0 {
		n.own(ctx, name, &out.Attr)
	}
	return child, errno
}

func (n *mapNode) Mknod(ctx context.Context, name string, mode, rdev uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	child, errno := n.LoopbackNode.Mknod(ctx, name, mode, rdev, out)
	if errno == 0 {
		n.own(ctx, name, &out.Attr)
	}
	return child, errno
}

func (n *mapNode) Symlink(ctx context.Context, target, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	child, errno := n.LoopbackNode.Symlink(ctx, target, name, out)
	if errno == 0 {
		n.own(ctx, name, &out.Attr)
	}
	return child, errno
}

func (n *mapNode) Link(ctx context.Context, target fs.InodeEmbedder, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	child, errno := n.LoopbackNode.Link(ctx, target, name, out)
	if errno == 0 {
		n.view(&out.Attr)
	}
	return child, errno
}

// Serve mounts raw at mountpoint with owners mapped for the container user
// (uid, gid), and serves it until it is unmounted or ctx is done.
func Serve(ctx context.Context, raw, mountpoint string, uid, gid uint32) error {
	// raw is a bind of the home, which the engine mounts shared, so raw is
	// its peer: the layer mounted on the home would appear on raw too, and
	// serve itself. A private raw receives nothing. A raw that is no mount
	// point (EINVAL) has no peers.
	if err := unix.Mount("", raw, "", unix.MS_PRIVATE, ""); err != nil && !errors.Is(err, unix.EINVAL) {
		return fmt.Errorf("make %s private: %w", raw, err)
	}
	root, err := fs.NewLoopbackRoot(raw)
	if err != nil {
		return fmt.Errorf("open %s: %w", raw, err)
	}
	loopback, ok := root.(*fs.LoopbackNode)
	if !ok {
		return fmt.Errorf("open %s: unexpected loopback node %T", raw, root)
	}
	node := &mapNode{LoopbackNode: loopback, uid: uid, gid: gid}
	timeout := time.Second
	server, err := fs.Mount(mountpoint, node, &fs.Options{
		AttrTimeout:  &timeout,
		EntryTimeout: &timeout,
		MountOptions: fuse.MountOptions{
			AllowOther:  true,
			DirectMount: true,
			FsName:      "otter-home",
			Name:        "otter",
			MaxWrite:    1 << 20,
			Options:     []string{"default_permissions"},
		},
	})
	if err != nil {
		return fmt.Errorf("mount the home layer at %s: %w", mountpoint, err)
	}
	stopped := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = server.Unmount()
		case <-stopped:
		}
	}()
	server.Wait()
	close(stopped)
	return nil
}
