// Command dist builds portable Linux and Windows amd64 archives from the repo root.
package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type archiveFile struct {
	name string
	data []byte
	mode int64
}

func writeArchive(out io.Writer, files []archiveFile, windows bool) (err error) {
	if windows {
		writer := zip.NewWriter(out)
		defer func() { err = errors.Join(err, writer.Close()) }()
		for _, file := range files {
			header := &zip.FileHeader{Name: "uptime-monitor/" + file.name, Method: zip.Deflate, Modified: time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)}
			header.SetMode(os.FileMode(file.mode))
			entry, createErr := writer.CreateHeader(header)
			if createErr != nil {
				return createErr
			}
			if _, err = entry.Write(file.data); err != nil {
				return err
			}
		}
		return nil
	}
	compressed := gzip.NewWriter(out)
	writer := tar.NewWriter(compressed)
	defer func() { err = errors.Join(err, writer.Close(), compressed.Close()) }()
	for _, file := range files {
		if err = writer.WriteHeader(&tar.Header{Name: "uptime-monitor/" + file.name, Mode: file.mode, Size: int64(len(file.data)), ModTime: time.Unix(0, 0), Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		if _, err = writer.Write(file.data); err != nil {
			return err
		}
	}
	return nil
}

// Remove inherited target/build overrides so both artifacts use these settings.
func targetEnvironment(environ []string, targetOS string) []string {
	env := make([]string, 0, len(environ)+5)
	for _, entry := range environ {
		name, _, _ := strings.Cut(entry, "=")
		switch strings.ToUpper(name) {
		case "GOOS", "GOARCH", "GOAMD64", "CGO_ENABLED", "GOFLAGS", "GOWORK":
			continue
		}
		env = append(env, entry)
	}
	return append(env, "GOOS="+targetOS, "GOARCH=amd64", "GOAMD64=v1", "CGO_ENABLED=0", "GOFLAGS=", "GOWORK=off")
}

func buildDistribution(output string) error {
	output = filepath.Clean(output)
	// Refuse replacement, including empty directories and symlinks.
	if _, err := os.Lstat(output); err == nil {
		return fmt.Errorf("output already exists: %s", output)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(output)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, ".uptime-dist-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	readme, err := os.ReadFile("README.md")
	if err != nil {
		return fmt.Errorf("run from the repository root: %w", err)
	}
	guide, err := os.ReadFile(filepath.Join("docs", "guide.md"))
	if err != nil {
		return fmt.Errorf("read bundled user guide: %w", err)
	}
	goName := "go"
	if runtime.GOOS == "windows" {
		goName += ".exe"
	}
	goTool := filepath.Join(runtime.GOROOT(), "bin", goName)
	var checksums strings.Builder
	for _, targetOS := range []string{"linux", "windows"} {
		binaryName := "uptime-monitor"
		extension := ".tar.gz"
		if targetOS == "windows" {
			binaryName += ".exe"
			extension = ".zip"
		}
		binaryPath := filepath.Join(stage, binaryName)
		command := exec.Command(goTool, "build", "-trimpath", "-buildvcs=true", "-o", binaryPath, ".")
		command.Env = targetEnvironment(os.Environ(), targetOS)
		if diagnostic, err := command.CombinedOutput(); err != nil {
			return fmt.Errorf("build %s/amd64: %w\n%s", targetOS, err, diagnostic)
		}
		binary, err := os.ReadFile(binaryPath)
		if err != nil {
			return err
		}
		if err := os.Remove(binaryPath); err != nil {
			return err
		}
		name := "uptime-monitor_" + targetOS + "_amd64" + extension
		file, err := os.Create(filepath.Join(stage, name))
		if err != nil {
			return err
		}
		archiveErr := writeArchive(file, []archiveFile{{binaryName, binary, 0755}, {"README.md", readme, 0644}, {"docs/guide.md", guide, 0644}}, targetOS == "windows")
		if err := errors.Join(archiveErr, file.Close()); err != nil {
			return err
		}
		data, err := os.ReadFile(filepath.Join(stage, name))
		if err != nil {
			return err
		}
		fmt.Fprintf(&checksums, "%x  %s\n", sha256.Sum256(data), name)
	}
	if err := os.WriteFile(filepath.Join(stage, "SHA256SUMS"), []byte(checksums.String()), 0644); err != nil {
		return err
	}
	// Publish the directory only after every build and archive succeeds.
	return os.Rename(stage, output)
}

func run(args []string, diagnostics io.Writer) int {
	flags := flag.NewFlagSet("dist", flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	output := flags.String("out", "dist", "new output directory; existing paths are never replaced")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 || *output == "" {
		fmt.Fprintln(diagnostics, "provide -out and no positional arguments")
		return 2
	}
	if err := buildDistribution(*output); err != nil {
		fmt.Fprintln(diagnostics, err)
		return 1
	}
	fmt.Fprintln(diagnostics, "Created Linux/Windows amd64 archives and SHA256SUMS in", *output)
	return 0
}

func main() { os.Exit(run(os.Args[1:], os.Stderr)) }
