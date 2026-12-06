// Package release manages the official Apple Silicon release assets.
package release

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dl4sec/hardshell/internal/provision"
	"golang.org/x/mod/semver"
)

// Set by the release build before signing.
var Version = "dev"
var BaseTag, KernelSHA, InitrdSHA string

const repository = "https://github.com/DL4Sec/hardshell/releases/download/"
const cliName = "hardshell-darwin-arm64"

var stableTag = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)
var checksum = regexp.MustCompile(`^[a-f0-9]{64}$`)

// Image resolves a pinned release image asset (or user-supplied override).
func Image(name, override string) (string, error) {
	return ImageWithStatus(name, override, nil)
}

// ImageWithStatus behaves like Image and reports download progress via status.
func ImageWithStatus(name, override string, status func(string)) (string, error) {
	if override != "" {
		info, err := os.Stat(override)
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("invalid image: %s", override)
		}
		return override, nil
	}
	digest := KernelSHA
	if name == "initramfs.cpio.gz" {
		digest = InitrdSHA
	}
	if !stableTag.MatchString(BaseTag) || !checksum.MatchString(digest) {
		return "", fmt.Errorf("this build has no pinned guest release; use make guest")
	}
	cache, err := provision.Cache()
	if err != nil {
		return "", err
	}
	baseRoot := filepath.Join(cache, "base")
	dir := filepath.Join(baseRoot, digest)
	unlock, err := provision.Lock(dir)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	if !provision.Verified(path, digest) {
		dlPrefix := "Downloading " + name
		var onProgress func(written, total int64)
		if status != nil {
			status(dlPrefix)
			onProgress = func(written, total int64) {
				status(provision.FormatDownload(dlPrefix, written, total))
			}
		}
		err = provision.DownloadWithProgress(repository+BaseTag+"/"+name, path, sha256.New(), digest, 0600, onProgress)
	}
	unlock()
	if err == nil {
		recordAndPruneBaseImages(baseRoot, BaseTag, KernelSHA, InitrdSHA, digest)
	}
	return path, err
}

type baseImageEntry struct {
	Tag       string `json:"tag"`
	KernelSHA string `json:"kernel_sha,omitempty"`
	InitrdSHA string `json:"initrd_sha,omitempty"`
}

func recordAndPruneBaseImages(baseRoot, tag, kernelSHA, initrdSHA, activeDigest string) {
	unlock, err := provision.Lock(baseRoot)
	if err != nil {
		return
	}
	defer unlock()

	indexPath := filepath.Join(baseRoot, "index.json")
	var entries []baseImageEntry
	if data, err := os.ReadFile(indexPath); err == nil {
		_ = json.Unmarshal(data, &entries)
	}
	updated := []baseImageEntry{{Tag: tag, KernelSHA: kernelSHA, InitrdSHA: initrdSHA}}
	for _, e := range entries {
		if e.Tag == tag && e.KernelSHA == kernelSHA && e.InitrdSHA == initrdSHA {
			continue
		}
		updated = append(updated, e)
		if len(updated) == 2 {
			break
		}
	}
	if data, err := json.Marshal(updated); err == nil {
		if os.WriteFile(indexPath+".tmp", data, 0600) == nil {
			_ = os.Rename(indexPath+".tmp", indexPath)
		}
	}
	keep := map[string]bool{activeDigest: true}
	for _, e := range updated {
		if e.KernelSHA != "" {
			keep[e.KernelSHA] = true
		}
		if e.InitrdSHA != "" {
			keep[e.InitrdSHA] = true
		}
	}
	dirs, err := os.ReadDir(baseRoot)
	if err != nil {
		return
	}
	for _, d := range dirs {
		if d.IsDir() && checksum.MatchString(d.Name()) && !keep[d.Name()] {
			_ = os.RemoveAll(filepath.Join(baseRoot, d.Name()))
		}
	}
}

func readURL(url string) ([]byte, error) {
	client := http.Client{Timeout: 30 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 2<<20))
}

func managedPaths() (string, string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	root := filepath.Join(home, ".local", "share", "hardshell", "releases")
	link := filepath.Join(home, ".local", "bin", "hardshell")
	target, err := os.Readlink(link)
	if err == nil && stableTag.MatchString(Version) && target == filepath.Join(root, Version, cliName) {
		exe, err := os.Executable()
		if err == nil {
			a, ea := os.Stat(exe)
			b, eb := os.Stat(target)
			if ea == nil && eb == nil && os.SameFile(a, b) {
				return root, link, nil
			}
		}
	}
	return "", "", fmt.Errorf("self-update requires the one-line installer; update this executable through its original installation method")
}

func Update(check bool) error {
	_, _, err := UpdateWithStatus(check, nil)
	return err
}

// UpdateWithStatus checks for or installs the latest stable release, reporting
// progress via status. It returns the latest tag and whether an update was installed.
func UpdateWithStatus(check bool, status func(string)) (string, bool, error) {
	var root, link string
	if !check {
		var err error
		root, link, err = managedPaths()
		if err != nil {
			return "", false, err
		}
		unlock, err := provision.Lock(root)
		if err != nil {
			return "", false, err
		}
		defer unlock()
		if _, _, err = managedPaths(); err != nil {
			return "", false, err
		}
		if status != nil {
			status("Checking latest release")
		}
	}
	data, err := readURL("https://api.github.com/repos/DL4Sec/hardshell/releases/latest")
	if err != nil {
		return "", false, err
	}
	var latest struct {
		Tag string `json:"tag_name"`
	}
	if err = json.Unmarshal(data, &latest); err != nil {
		return "", false, err
	}
	tag := latest.Tag
	if !stableTag.MatchString(tag) || !semver.IsValid(tag) {
		return "", false, fmt.Errorf("invalid stable release tag %q", tag)
	}
	if check {
		fmt.Printf("Installed %s, latest stable %s\n", Version, tag)
		return tag, false, nil
	}
	if semver.Compare(tag, Version) <= 0 {
		return tag, false, nil
	}
	if err := installUpdateWithStatus(root, link, tag, status); err != nil {
		return tag, false, err
	}
	return tag, true, nil
}

func installUpdate(root, link, tag string) error {
	return installUpdateWithStatus(root, link, tag, nil)
}

func installUpdateWithStatus(root, link, tag string, status func(string)) error {
	prefix := repository + tag + "/"
	sums, err := readURL(prefix + "SHA256SUMS")
	if err != nil {
		return err
	}
	var digest string
	scan := bufio.NewScanner(strings.NewReader(string(sums)))
	for scan.Scan() {
		f := strings.Fields(scan.Text())
		if len(f) == 2 && f[1] == cliName {
			digest = f[0]
		}
	}
	if err := scan.Err(); err != nil {
		return err
	}
	if !checksum.MatchString(digest) {
		return fmt.Errorf("missing valid CLI checksum")
	}
	dir := filepath.Join(root, tag)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, cliName)
	dlPrefix := "Downloading hardshell " + tag
	var onProgress func(written, total int64)
	if status != nil {
		status(dlPrefix)
		onProgress = func(written, total int64) {
			status(provision.FormatDownload(dlPrefix, written, total))
		}
	}
	if err = provision.DownloadWithProgress(prefix+cliName, path, sha256.New(), digest, 0755, onProgress); err != nil {
		return err
	}
	if status != nil {
		status("Verifying release signature")
	}
	if err = exec.Command("/usr/bin/codesign", "--verify", "--strict", "--arch", "arm64", path).Run(); err != nil {
		return fmt.Errorf("invalid CLI signature: %w", err)
	}
	plist, err := exec.Command("/usr/bin/codesign", "-d", "--xml", "--entitlements", "-", path).Output()
	if err != nil {
		return err
	}
	cmd := exec.Command("/usr/bin/plutil", "-extract", "com\\.apple\\.security\\.virtualization", "raw", "-o", "-", "-")
	cmd.Stdin = strings.NewReader(string(plist))
	value, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(value)) != "true" {
		return fmt.Errorf("CLI lacks virtualization entitlement")
	}
	out, err := exec.Command(path, "version").Output()
	if err != nil || strings.TrimSpace(string(out)) != "hardshell "+tag {
		return fmt.Errorf("staged CLI version mismatch")
	}
	tmp, err := os.MkdirTemp(filepath.Dir(link), ".hardshell-update-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	next := filepath.Join(tmp, "hardshell")
	if err = os.Symlink(path, next); err != nil {
		return err
	}
	if err = os.Rename(next, link); err != nil {
		return err
	}
	pruneReleases(root, tag, Version)
	return nil
}

func pruneReleases(root string, keepTags ...string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	var tags []string
	for _, e := range entries {
		if e.IsDir() && stableTag.MatchString(e.Name()) {
			tags = append(tags, e.Name())
		}
	}
	slices.SortFunc(tags, func(a, b string) int { return semver.Compare(b, a) })
	keep := map[string]bool{}
	for _, k := range keepTags {
		if stableTag.MatchString(k) {
			keep[k] = true
		}
	}
	for _, t := range tags {
		if len(keep) >= 2 {
			break
		}
		keep[t] = true
	}
	for _, t := range tags {
		if !keep[t] {
			_ = os.RemoveAll(filepath.Join(root, t))
		}
	}
}
