package common

import (
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/gin-contrib/static"
)

// Credit: https://github.com/gin-contrib/static/issues/19

type embedFileSystem struct {
	http.FileSystem
}

func (e *embedFileSystem) Exists(prefix string, path string) bool {
	file, err := e.Open(path)
	if err != nil {
		return false
	}
	_ = file.Close()
	return true
}

func (e *embedFileSystem) Open(name string) (http.File, error) {
	if name == "/" {
		// This will make sure the index page goes to NoRouter handler,
		// which will use the replaced index bytes with analytic codes.
		return nil, os.ErrNotExist
	}
	return e.FileSystem.Open(name)
}

func EmbedFolder(fsEmbed fs.FS, targetPath string) static.ServeFileSystem {
	efs, err := fs.Sub(fsEmbed, targetPath)
	if err != nil {
		panic(err)
	}
	return &embedFileSystem{
		FileSystem: http.FS(efs),
	}
}

type archivedAssetFileSystem struct {
	primary    static.ServeFileSystem
	archiveDir http.FileSystem
}

func (a *archivedAssetFileSystem) Exists(prefix string, requestPath string) bool {
	file, err := a.Open(requestPath)
	if err != nil {
		return false
	}
	_ = file.Close()
	return true
}

func (a *archivedAssetFileSystem) Open(name string) (http.File, error) {
	file, err := a.primary.Open(name)
	if err == nil {
		return file, nil
	}

	archiveName, ok := archivedAssetName(name)
	if !ok {
		return nil, err
	}
	archivedFile, archiveErr := a.archiveDir.Open(archiveName)
	if archiveErr != nil {
		return nil, archiveErr
	}
	info, archiveErr := archivedFile.Stat()
	if archiveErr != nil || info.IsDir() {
		_ = archivedFile.Close()
		if archiveErr != nil {
			return nil, archiveErr
		}
		return nil, os.ErrNotExist
	}
	return archivedFile, nil
}

func archivedAssetName(name string) (string, bool) {
	cleaned := path.Clean("/" + strings.TrimPrefix(name, "/"))
	if !strings.HasPrefix(cleaned, "/assets/") {
		return "", false
	}
	archiveName := strings.TrimPrefix(cleaned, "/assets/")
	if archiveName == "" || archiveName == "." {
		return "", false
	}
	return archiveName, true
}

// WithAssetArchive serves the current embedded build first, then falls back to
// a persistent archive for missing hashed /assets/* files from recent builds.
func WithAssetArchive(primary static.ServeFileSystem, archiveDir string) static.ServeFileSystem {
	return &archivedAssetFileSystem{
		primary:    primary,
		archiveDir: http.Dir(archiveDir),
	}
}

// SyncAssetArchive copies the current embedded build assets into a persistent
// directory. Hashed assets are immutable, so retaining multiple releases is
// safe and lets warm browser tabs finish lazy-loading across a blue-green
// cutover. Do not prune by file mtime: a release may remain active longer than
// the browser cache window, so file age does not represent retirement age.
func SyncAssetArchive(source fs.FS, sourcePath string, archiveDir string) error {
	if strings.TrimSpace(archiveDir) == "" {
		return fmt.Errorf("asset archive directory is empty")
	}
	if err := os.MkdirAll(archiveDir, 0o750); err != nil {
		return fmt.Errorf("create asset archive: %w", err)
	}

	err := fs.WalkDir(source, sourcePath, func(sourceName string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		sourcePrefix := strings.TrimSuffix(sourcePath, "/") + "/"
		relativeName := strings.TrimPrefix(sourceName, sourcePrefix)
		if relativeName == sourceName || !fs.ValidPath(relativeName) {
			return fmt.Errorf("invalid embedded asset path %q", sourceName)
		}
		data, err := fs.ReadFile(source, sourceName)
		if err != nil {
			return fmt.Errorf("read embedded asset %q: %w", sourceName, err)
		}
		destination := filepath.Join(archiveDir, filepath.FromSlash(relativeName))
		if err := writeArchivedAsset(destination, data); err != nil {
			return fmt.Errorf("archive asset %q: %w", relativeName, err)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("walk embedded assets: %w", err)
	}

	return nil
}

func writeArchivedAsset(destination string, data []byte) error {
	directory := filepath.Dir(destination)
	if err := os.MkdirAll(directory, 0o750); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(directory, ".beefapi-asset-*")
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	defer func() {
		_ = os.Remove(temporaryName)
	}()
	if err := temporary.Chmod(0o644); err != nil {
		_ = temporary.Close()
		return err
	}
	if _, err := temporary.Write(data); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryName, destination)
}
