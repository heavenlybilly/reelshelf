//go:build linux || darwin

package fileimports

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
	"reelshelf/server/internal/fileguard"
)

var errTargetExists = errors.New("import target exists")

// Open each component without following symlinks. All writes below use the
// pinned parent descriptors, including publication and source cleanup.
func openImportParent(root, relative string, create bool) (*os.File, string, error) {
	if _, err := fileguard.ValidateRelativePath(relative); err != nil {
		return nil, "", err
	}
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, "", err
	}
	parts := strings.Split(relative, "/")
	for _, part := range parts[:len(parts)-1] {
		if create {
			if err = unix.Mkdirat(fd, part, 0777); err == nil {
				err = unix.Fsync(fd)
			}
			if err != nil && !errors.Is(err, unix.EEXIST) {
				unix.Close(fd)
				return nil, "", err
			}
		}
		next, err := unix.Openat(fd, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		unix.Close(fd)
		if err != nil {
			return nil, "", err
		}
		fd = next
	}
	return os.NewFile(uintptr(fd), filepath.Join(root, filepath.Dir(relative))), parts[len(parts)-1], nil
}

func openAt(parent *os.File, name string, flags int, mode uint32) (*os.File, error) {
	fd, err := unix.Openat(int(parent.Fd()), name, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, mode)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func identityAt(parent *os.File, name string) (string, error) {
	f, err := openAt(parent, name, unix.O_RDONLY, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return regularIdentity(f)
}
func regularIdentity(f *os.File) (string, error) {
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("import path is not a regular file")
	}
	return fileguard.FileIdentity(info)
}
func verifyAt(parent *os.File, name, expected string) error {
	current, err := identityAt(parent, name)
	if err != nil {
		return err
	}
	if current != expected {
		return fmt.Errorf("import file identity changed: %s", name)
	}
	return nil
}
func verifyParent(parent *os.File) error {
	pinned, err := parent.Stat()
	if err != nil {
		return err
	}
	current, err := os.Lstat(parent.Name())
	if err != nil {
		return err
	}
	if !os.SameFile(pinned, current) {
		return errors.New("import parent directory changed")
	}
	return nil
}

type transferJournal struct {
	temporaryName     string
	temporaryCreated  func(string) error
	beforePublication func(TransferReceipt) error
}

func transferFiles(ctx context.Context, p Preview, media string, checkRoots, recheck func() error, progress func(int64), commit func(TransferReceipt) error, journals ...transferJournal) (TransferReceipt, error) {
	var journal transferJournal
	if len(journals) > 0 {
		journal = journals[0]
	}
	var receipt TransferReceipt
	if err := checkRoots(); err != nil {
		return receipt, err
	}
	sourceDir, sourceName, err := openImportParent(p.Source.RootPath, p.Source.RelativePath, false)
	if err != nil {
		return receipt, err
	}
	defer sourceDir.Close()
	source, err := openAt(sourceDir, sourceName, unix.O_RDONLY, 0)
	if err != nil {
		return receipt, err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return receipt, err
	}
	identity, err := regularIdentity(source)
	if err != nil {
		return receipt, err
	}
	if identity != p.Source.FileIdentity || info.Size() != p.Source.SizeBytes || !fileguard.SinglePhysicalLink(info) {
		return receipt, errors.New("import source changed")
	}
	targetDir, targetName, err := openImportParent(media, p.TargetPath, true)
	if err != nil {
		return receipt, err
	}
	defer targetDir.Close()
	checkPaths := func() error {
		if err := checkRoots(); err != nil {
			return err
		}
		if err := verifyParent(sourceDir); err != nil {
			return err
		}
		return verifyParent(targetDir)
	}
	beforePublish := func() error {
		if err := recheck(); err != nil {
			return err
		}
		if err := checkPaths(); err != nil {
			return err
		}
		return verifyAt(sourceDir, sourceName, identity)
	}
	if err = source.Sync(); err != nil {
		return receipt, err
	}
	if err = beforePublish(); err != nil {
		return receipt, err
	}
	// linkat is atomic and never replaces an existing name. On the same device
	// it publishes the existing inode, allowing commit before removing its old name.
	if journal.beforePublication != nil {
		if err = journal.beforePublication(TransferReceipt{p.TargetPath, identity, p.Source.SizeBytes, false}); err != nil {
			return receipt, err
		}
	}
	err = unix.Linkat(int(sourceDir.Fd()), sourceName, int(targetDir.Fd()), targetName, 0)
	switch {
	case err == nil:
		receipt = TransferReceipt{p.TargetPath, identity, p.Source.SizeBytes, false}
	case errors.Is(err, unix.EXDEV), errors.Is(err, unix.EOPNOTSUPP), errors.Is(err, unix.EPERM):
		receipt, err = copyAndPublish(ctx, source, targetDir, targetName, p, beforePublish, progress, journal)
		if err != nil {
			return receipt, err
		}
	case errors.Is(err, unix.EEXIST):
		return receipt, errTargetExists
	default:
		return receipt, err
	}
	if err = verifyAt(targetDir, targetName, receipt.TargetIdentity); err != nil {
		return receipt, err
	}
	if err = targetDir.Sync(); err != nil {
		return receipt, err
	}
	if err = checkPaths(); err != nil {
		return receipt, err
	}
	if err = verifyAt(sourceDir, sourceName, identity); err != nil {
		return receipt, err
	}
	if err = commit(receipt); err != nil {
		return receipt, err
	}
	if err = ctx.Err(); err != nil {
		return receipt, err
	}
	if err = checkPaths(); err != nil {
		return receipt, err
	}
	if err = verifyAt(targetDir, targetName, receipt.TargetIdentity); err != nil {
		return receipt, err
	}
	if err = verifyAt(sourceDir, sourceName, identity); err != nil {
		return receipt, err
	}
	if err = unix.Unlinkat(int(sourceDir.Fd()), sourceName, 0); err != nil {
		return receipt, err
	}
	if err = sourceDir.Sync(); err != nil {
		return receipt, err
	}
	if progress != nil {
		progress(p.Source.SizeBytes)
	}
	return receipt, nil
}

func copyAndPublish(ctx context.Context, source, targetDir *os.File, targetName string, p Preview, beforePublish func() error, progress func(int64), journal transferJournal) (receipt TransferReceipt, err error) {
	tmpName := journal.temporaryName
	if tmpName == "" {
		tmpName = ".reelshelf-import-" + rand.Text() + ".part"
	}
	tmp, err := openAt(targetDir, tmpName, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL, 0600)
	if err != nil {
		return receipt, err
	}
	defer tmp.Close()
	// Only remove the temporary name if it still refers to our open file.
	defer func() {
		a, e := regularIdentity(tmp)
		if e == nil && verifyAt(targetDir, tmpName, a) == nil {
			if e = unix.Unlinkat(int(targetDir.Fd()), tmpName, 0); e != nil {
				err = errors.Join(err, e)
			} else if e = targetDir.Sync(); e != nil {
				err = errors.Join(err, e)
			}
		}
	}()
	if journal.temporaryCreated != nil {
		identity, err := regularIdentity(tmp)
		if err != nil {
			return receipt, err
		}
		if err = journal.temporaryCreated(identity); err != nil {
			return receipt, err
		}
	}
	hash := sha256.New()
	buf := make([]byte, 1024*1024)
	var written int64
	for {
		if err = ctx.Err(); err != nil {
			return receipt, err
		}
		n, readErr := source.Read(buf)
		if n > 0 {
			if int64(n) > p.Source.SizeBytes-written {
				return receipt, errors.New("import source grew during copy")
			}
			if _, err = io.MultiWriter(tmp, hash).Write(buf[:n]); err != nil {
				return receipt, err
			}
			written += int64(n)
			if progress != nil {
				progress(written)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return receipt, readErr
		}
	}
	if written != p.Source.SizeBytes {
		return receipt, errors.New("import source size changed during copy")
	}
	sourceInfo, err := source.Stat()
	if err != nil {
		return receipt, err
	}
	if err = tmp.Chmod(sourceInfo.Mode().Perm()); err != nil {
		return receipt, err
	}
	if err = tmp.Sync(); err != nil {
		return receipt, err
	}
	if _, err = tmp.Seek(0, io.SeekStart); err != nil {
		return receipt, err
	}
	actual := sha256.New()
	if _, err = io.Copy(actual, tmp); err != nil {
		return receipt, err
	}
	if !bytes.Equal(hash.Sum(nil), actual.Sum(nil)) {
		return receipt, errors.New("import copy checksum mismatch")
	}
	if err = beforePublish(); err != nil {
		return receipt, err
	}
	identity, err := regularIdentity(tmp)
	if err != nil {
		return receipt, err
	}
	if err = verifyAt(targetDir, tmpName, identity); err != nil {
		return receipt, err
	}
	if journal.beforePublication != nil {
		if err = journal.beforePublication(TransferReceipt{p.TargetPath, identity, written, true}); err != nil {
			return receipt, err
		}
	}
	err = publishCopy(int(targetDir.Fd()), tmpName, targetName)
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.EOPNOTSUPP) {
		err = unix.Linkat(int(targetDir.Fd()), tmpName, int(targetDir.Fd()), targetName, 0)
	}
	if errors.Is(err, unix.EEXIST) {
		return receipt, errTargetExists
	}
	if err != nil {
		return receipt, err
	}
	return TransferReceipt{p.TargetPath, identity, written, true}, nil
}

func removeVerified(parent *os.File, name, identity string) error {
	if err := verifyParent(parent); err != nil {
		return err
	}
	if err := verifyAt(parent, name, identity); err != nil {
		return err
	}
	if err := unix.Unlinkat(int(parent.Fd()), name, 0); err != nil {
		return err
	}
	return parent.Sync()
}
