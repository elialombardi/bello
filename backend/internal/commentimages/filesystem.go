package commentimages

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

type Filesystem struct {
	dir string
}

func OpenFilesystem(dir string) (*Filesystem, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Filesystem{dir: dir}, nil
}

func (f *Filesystem) file(key string) (string, error) {
	name, ok := strings.CutPrefix(key, "card-comments/")
	id, err := uuid.Parse(name)
	if !ok || err != nil || id.String() != name {
		return "", errors.New("invalid comment image key")
	}
	return filepath.Join(f.dir, name), nil
}

func (f *Filesystem) Put(ctx context.Context, key, _ string, data []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name, err := f.file(key)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(data)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	return errors.Join(writeErr, file.Close())
}

func (f *Filesystem) Get(ctx context.Context, key string, size int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name, err := f.file(key)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return readImage(file, size)
}

func (f *Filesystem) Delete(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name, err := f.file(key)
	if err != nil {
		return err
	}
	if err := os.Remove(name); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
