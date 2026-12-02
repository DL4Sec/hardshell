package agent

import (
	"fmt"
	"io/fs"
	"regexp"
	"strings"
)

// Distribution describes npm packages containing Linux guest executables.
type Distribution struct {
	Packages       []PackageSpec      `json:"packages"`
	Files          []DistributionFile `json:"files"`
	VersionPackage string             `json:"version_package,omitempty"` // Upstream version source for a forced local install.
}
type PackageSpec struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}
type DistributionFile struct {
	Source   string `json:"source"`
	Binary   string `json:"binary"`
	Optional bool   `json:"optional,omitempty"`
}

var npmName = regexp.MustCompile(`^(@[a-z0-9][a-z0-9._-]*/)?[a-z0-9][a-z0-9._-]*$`)
var executableName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)
var versionTag = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.+-]*$`)

func (d Distribution) validate(mainBinary string) error {
	if len(d.Packages) == 0 {
		return fmt.Errorf("missing packages")
	}
	if d.VersionPackage != "" && !npmName.MatchString(d.VersionPackage) {
		return fmt.Errorf("invalid version package")
	}
	for _, p := range d.Packages {
		name := strings.ReplaceAll(p.Name, "{arch}", "arm64")
		tag := strings.NewReplacer("{arch}", "arm64", "{version}", "1.0.0").Replace(p.Version)
		if !npmName.MatchString(name) || !strings.Contains(p.Version, "{version}") || !versionTag.MatchString(tag) {
			return fmt.Errorf("invalid package template %q at %q", p.Name, p.Version)
		}
		if p.Version != "{version}" && d.VersionPackage == "" {
			return fmt.Errorf("version_package required for platform-specific versions")
		}
	}
	requiredMain := false
	seen := map[string]bool{}
	for _, f := range d.Files {
		source := strings.ReplaceAll(f.Source, "{target}", "aarch64-unknown-linux-musl")
		if !fs.ValidPath(source) || !strings.HasPrefix(source, "package/") || strings.ContainsAny(source, "{}\\") || !executableName.MatchString(f.Binary) || seen[source] {
			return fmt.Errorf("invalid file mapping %q to %q", f.Source, f.Binary)
		}
		seen[source] = true
		if f.Binary == mainBinary && !f.Optional {
			requiredMain = true
		}
	}
	if !requiredMain {
		return fmt.Errorf("missing required binary %q", mainBinary)
	}
	return nil
}
