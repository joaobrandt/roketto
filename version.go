package main

import (
	"runtime/debug"
	"strings"
)

// version is the release a build is of, such as "1.2.0". Releases set it
// with -ldflags "-X main.version=1.2.0"; other builds leave it empty.
var version string

// currentVersion is the release this build is of. A build that was not given
// one falls back to the version Go stamps into it, from the module when it is
// installed with go install, or from a git checkout's tag and commit, and to
// "dev" when there is neither, as in a container built from bare sources.
func currentVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return strings.TrimPrefix(info.Main.Version, "v")
	}
	return "dev"
}
