package channel

import (
	"crypto/sha256"
	"encoding/hex"
	"github.com/google/uuid"
	"github.com/finalfactory/finalcloud/modules/desk/internal/db"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const MaxFilesSize = 20 << 20

type File struct {
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Data        []byte `json:"data"`
}

func ReadFile(r io.Reader, limit int64) ([]byte, error) {
	if limit <= 0 {
		return nil, db.ErrInvalid
	}
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if int64(len(b)) > limit {
		return nil, db.ErrInvalid
	}
	return b, err
}

type Blobs string

func (b Blobs) Save(m *db.Message, files []File) error {
	if len(files) == 0 {
		return nil
	}
	if len(files) > 10 {
		return db.ErrInvalid
	}
	if err := os.MkdirAll(string(b), 0700); err != nil {
		return err
	}
	left := MaxFilesSize
	for i, f := range files {
		left -= len(f.Data)
		if left < 0 || len(f.Data) == 0 || strings.ContainsAny(f.Filename+f.ContentType, "\r\n\x00") || len(f.Filename) > 255 {
			return db.ErrInvalid
		}
		name := filepath.Base(strings.ReplaceAll(f.Filename, "\\", "/"))
		if name == "." || name == ".." || name == "/" {
			return db.ErrInvalid
		}
		files[i].Filename = name
		sum := sha256.Sum256(f.Data)
		hash := hex.EncodeToString(sum[:])
		path := filepath.Join(string(b), hash)
		if _, err := os.Stat(path); os.IsNotExist(err) {
			temp, e := os.CreateTemp(string(b), "upload-")
			if e != nil {
				return e
			}
			defer os.Remove(temp.Name())
			_, e = temp.Write(f.Data)
			closeErr := temp.Close()
			if e != nil {
				return e
			}
			if closeErr != nil {
				return closeErr
			}
			if e = os.Rename(temp.Name(), path); e != nil {
				return e
			}
		} else if err != nil {
			return err
		}
		m.Files = append(m.Files, db.Attachment{ID: uuid.NewString(), MessageID: m.ID, Filename: name, ContentType: f.ContentType, Size: int64(len(f.Data)), SHA: hash, Created: time.Now()})
	}
	return nil
}
func (b Blobs) Open(hash string) (*os.File, error) {
	if _, err := hex.DecodeString(hash); err != nil || len(hash) != 64 {
		return nil, db.ErrInvalid
	}
	return os.Open(filepath.Join(string(b), hash))
}
