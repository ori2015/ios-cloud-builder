package runner

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// packageExtractedIPA writes the application as an IPA without any Apple tool, so the trusted packaging job
// does not have to wait for a Mac. It is for an application that extractUnsignedIPA produced: plain files and
// folders only, no links and no extended attributes. The signing job extracts, signs and packs it again.
func packageExtractedIPA(_ executor, appPath, outputPath string) (err error) {
	if err := os.MkdirAll(filepath.Dir(outputPath), 0700); err != nil {
		return errors.New("prepare IPA output")
	}
	_ = os.Remove(outputPath)
	output, err := os.OpenFile(outputPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return errors.New("prepare IPA output")
	}
	archive := zip.NewWriter(output)
	defer func() {
		// The archive's directory is written on Close, so a failure there is a failed package.
		if closeErr := errors.Join(archive.Close(), output.Close()); err == nil && closeErr != nil {
			err = errors.New("finish IPA package")
		}
		if err != nil {
			_ = os.Remove(outputPath)
		}
	}()
	payload := &zip.FileHeader{Name: "Payload/"}
	payload.SetMode(fs.ModeDir | 0755)
	if _, err := archive.CreateHeader(payload); err != nil {
		return errors.New("package IPA payload")
	}
	root := filepath.Dir(appPath)
	return filepath.WalkDir(appPath, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return errors.New("read application")
		}
		info, err := entry.Info()
		if err != nil {
			return errors.New("read application")
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return errors.New("unsupported application member")
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return errors.New("read application")
		}
		header, err := zip.FileInfoHeader(info)
		if err != nil {
			return errors.New("package application member")
		}
		header.Name = "Payload/" + filepath.ToSlash(relative)
		if info.IsDir() {
			header.Name += "/"
			_, err = archive.CreateHeader(header)
		} else {
			header.Method = zip.Deflate
			err = copyIntoArchive(archive, header, path)
		}
		if err != nil {
			return fmt.Errorf("package application member: %w", err)
		}
		return nil
	})
}

func copyIntoArchive(archive *zip.Writer, header *zip.FileHeader, path string) error {
	source, err := os.Open(path)
	if err != nil {
		return errors.New("open file")
	}
	defer func() { _ = source.Close() }()
	target, err := archive.CreateHeader(header)
	if err != nil {
		return errors.New("write header")
	}
	if _, err := io.Copy(target, source); err != nil {
		return errors.New("copy file")
	}
	return nil
}
