package msgconv

import (
	"archive/zip"
	"bytes"
	"embed"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
)

//go:embed qqfaces/faces.zip
var faceArchive []byte

//go:embed qqfaces/extra/*.png
var extraFaces embed.FS

// Only the ZIP directory is parsed up front. Individual PNGs are read on
// first use and the resulting Matrix URI is cached by faceURL.
var builtInFaces = sync.OnceValues(func() (*zip.Reader, error) {
	return zip.NewReader(bytes.NewReader(faceArchive), int64(len(faceArchive)))
})

func (store *faceStore) read(name string) ([]byte, error) {
	if store.dir != "" {
		data, err := os.ReadFile(filepath.Join(store.dir, name))
		if err == nil || !errors.Is(err, fs.ErrNotExist) {
			return data, err
		}
	}
	if data, err := extraFaces.ReadFile("qqfaces/extra/" + name); err == nil {
		return data, nil
	}
	assets, err := builtInFaces()
	if err != nil {
		return nil, err
	}
	return fs.ReadFile(assets, name)
}
