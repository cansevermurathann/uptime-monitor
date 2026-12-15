package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// The staging name deliberately does not end in .prom: textfile collectors
// must not discover partial snapshots. Keep it on the destination filesystem.
type metricSnapshot struct {
	file *os.File
	path string
}

func validateMetricSnapshotPath(path string) error {
	if filepath.Ext(path) != ".prom" {
		return errors.New("snapshot requires .prom extension")
	}
	info, err := os.Lstat(path)
	if err == nil && !info.Mode().IsRegular() {
		return errors.New("snapshot destination must be a regular file")
	}
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	parent, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return err
	}
	if !parent.IsDir() {
		return errors.New("snapshot parent must be a directory")
	}
	return nil
}

func newMetricSnapshot(path string) (*metricSnapshot, error) {
	if err := validateMetricSnapshotPath(path); err != nil {
		return nil, err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".uptime-monitor-*")
	if err != nil {
		return nil, err
	}
	return &metricSnapshot{file: file, path: path}, nil
}

func (s *metricSnapshot) cleanup() {
	s.file.Close()
	os.Remove(s.file.Name())
}

// Rename is the commit point. Never truncate or remove the previous snapshot.
// Unix provides atomic replacement on one filesystem; other platforms expose
// the guarantees of os.Rename. Sync the content before publishing, but do not
// claim directory durability across power loss.
func (s *metricSnapshot) publish(ctx context.Context, write func(io.Writer) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := write(s.file); err != nil {
		return err
	}
	if err := s.file.Sync(); err != nil {
		return err
	}
	if err := s.file.Chmod(0644); err != nil {
		return err
	}
	if err := s.file.Close(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(s.file.Name(), s.path)
}
