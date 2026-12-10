package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/unix"
)

// All filesystem operations stay relative to held directory descriptors. A
// renamed parent or a newly inserted symlink cannot redirect a later open.
type downloadFiles struct {
	root, cache, target int
	name, partial       string
}

func openDirectoryAt(parent int, path string, create bool, mode uint32) (int, error) {
	fd, err := unix.Openat(parent, ".", cleanupDirectoryOpenFlags, 0)
	if err != nil {
		return -1, err
	}
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			unix.Close(fd)
			return -1, errors.New("非法下载路径")
		}
		if create {
			err = unix.Mkdirat(fd, part, mode)
			if err != nil && !errors.Is(err, unix.EEXIST) {
				unix.Close(fd)
				return -1, err
			}
		}
		next, err := unix.Openat(fd, part, cleanupDirectoryOpenFlags, 0)
		unix.Close(fd)
		if err != nil {
			return -1, err
		}
		fd = next
	}
	return fd, nil
}

func openDownloadFiles(root, relative, id string) (*downloadFiles, error) {
	if !filepath.IsAbs(root) {
		return nil, errors.New("下载目录必须是绝对路径")
	}
	if _, err := safeRelative(relative); err != nil {
		return nil, err
	}
	if _, err := safeRelative(id); err != nil || strings.Contains(id, "/") {
		return nil, errors.New("任务标识无效")
	}
	// macOS development uses system-owned /var and /tmp aliases. Linux
	// package paths are never canonicalized through symlinks.
	if runtime.GOOS == "darwin" {
		for _, alias := range []string{"/var", "/tmp"} {
			if root == alias || strings.HasPrefix(root, alias+"/") {
				root = "/private" + root
				break
			}
		}
	}
	base, err := unix.Open("/", cleanupDirectoryOpenFlags, 0)
	if err != nil {
		return nil, err
	}
	defer unix.Close(base)
	d := &downloadFiles{root: -1, cache: -1, target: -1, name: filepath.Base(relative), partial: id + ".part"}
	ok := false
	defer func() {
		if !ok {
			d.Close()
		}
	}()
	d.root, err = openDirectoryAt(base, filepath.Clean(root), false, 0)
	if err != nil {
		return nil, err
	}
	d.target, err = openDirectoryAt(d.root, filepath.Dir(relative), true, 0750)
	if err != nil {
		return nil, err
	}
	d.cache, err = openDirectoryAt(d.root, ".quarkdrive-part", true, 0700)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err = unix.Fstat(d.cache, &st); err != nil {
		return nil, err
	}
	if st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0 {
		return nil, errors.New("下载缓存目录必须归应用所有且仅应用可访问")
	}
	ok = true
	return d, nil
}
func (d *downloadFiles) Close() {
	for _, fd := range []int{d.root, d.cache, d.target} {
		if fd >= 0 {
			unix.Close(fd)
		}
	}
}
func regularFileAt(dir int, name string, flags int) (*os.File, error) {
	fd, err := unix.Openat(dir, name, flags|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	err = unix.Fstat(fd, &st)
	if err == nil && (st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Uid != uint32(os.Geteuid())) {
		err = errors.New("下载文件必须为应用所有的普通文件，且不能有其他硬链接")
	}
	if err != nil {
		unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}
func (d *downloadFiles) OpenPartial() (*os.File, bool, error) {
	f, err := regularFileAt(d.cache, d.partial, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL)
	if err == nil {
		return f, true, nil
	}
	if !errors.Is(err, unix.EEXIST) {
		return nil, false, err
	}
	f, err = regularFileAt(d.cache, d.partial, unix.O_RDWR)
	return f, false, err
}
func (d *downloadFiles) ExistingDigest() (string, error) {
	f, err := regularFileAt(d.target, d.name, unix.O_RDONLY)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	return sha256RangeFile(f, 0, st.Size())
}
func (d *downloadFiles) Publish(f *os.File) error {
	if err := f.Sync(); err != nil {
		return err
	}
	// The private cache directory prevents other NAS users replacing this name.
	var named, opened unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &opened); err != nil {
		return err
	}
	if err := unix.Fstatat(d.cache, d.partial, &named, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if named.Dev != opened.Dev || named.Ino != opened.Ino || named.Nlink != 1 {
		return errors.New("下载缓存已变化，拒绝发布")
	}
	if err := unix.Linkat(d.cache, d.partial, d.target, d.name, 0); err != nil {
		if errors.Is(err, unix.EEXIST) {
			return errors.New("目标文件已存在，未覆盖；请更换目录或重命名")
		}
		return err
	}
	if err := unix.Unlinkat(d.cache, d.partial, 0); err != nil {
		return err
	}
	fd, err := unix.Openat(d.target, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err == nil {
		_ = unix.Fsync(fd)
		_ = unix.Close(fd)
	}
	return nil
}
