package model_catalog_svc

import (
	"fmt"
	"os"
	"path/filepath"
)

// FileName 是本机存下的那一份在数据目录里的文件名。
const FileName = "model-catalog.json"

// Store 存取本机的那一份。没存过时 Load 返回 os.ErrNotExist。
type Store interface {
	Load() ([]byte, error)
	Save(data []byte) error
}

type fileStore string

// NewFileStore 存在一个文件里,整份原子替换。
func NewFileStore(path string) Store { return fileStore(path) }

func (p fileStore) Load() ([]byte, error) { return os.ReadFile(string(p)) }

func (p fileStore) Save(data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(string(p)), filepath.Base(string(p))+".*")
	if err != nil {
		return fmt.Errorf("create model catalog file: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("write model catalog file: %w", err)
	}
	if err := os.Rename(tmp.Name(), string(p)); err != nil {
		return fmt.Errorf("replace model catalog file: %w", err)
	}
	return nil
}
