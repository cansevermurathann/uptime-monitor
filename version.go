package main

import (
	"encoding/json"
	"io"
	"runtime"
	"runtime/debug"
)

// versionInfo deliberately excludes module paths and arbitrary build settings.
// Unknown VCS metadata is omitted rather than presented as a clean checkout.
type versionInfo struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Revision  string `json:"revision,omitempty"`
	Modified  *bool  `json:"modified,omitempty"`
	GoVersion string `json:"go_version"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
}

func versionFromBuild(info *debug.BuildInfo, goVersion, goos, goarch string) versionInfo {
	result := versionInfo{Name: "uptime-monitor", Version: "devel", GoVersion: goVersion, OS: goos, Arch: goarch}
	if info == nil {
		return result
	}
	if info.Main.Version != "" && info.Main.Version != "(devel)" {
		result.Version = info.Main.Version
	}
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			result.Revision = setting.Value
		case "vcs.modified":
			switch setting.Value {
			case "true":
				value := true
				result.Modified = &value
			case "false":
				value := false
				result.Modified = &value
			}
		}
	}
	return result
}

func writeVersion(out io.Writer) error {
	info, _ := debug.ReadBuildInfo()
	return json.NewEncoder(out).Encode(versionFromBuild(info, runtime.Version(), runtime.GOOS, runtime.GOARCH))
}
