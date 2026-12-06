package provision

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/dl4sec/hardshell/internal/agent"
)

var versionPattern = regexp.MustCompile(`[0-9]+\.[0-9]+\.[0-9]+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?\b`)

type metadata struct {
	Version string
	Dist    struct{ Tarball, Integrity string }
}

func resolve(profile agent.AgentProfile, version, arch string) (metadata, error) {
	expand := strings.NewReplacer("{arch}", arch, "{version}", version)
	for _, pkg := range profile.Distribution.Packages {
		tag := expand.Replace(pkg.Version)
		resp, err := client.Get("https://registry.npmjs.org/" + expand.Replace(pkg.Name) + "/" + url.PathEscape(tag))
		if err != nil {
			return metadata{}, err
		}
		if resp.StatusCode == 404 {
			resp.Body.Close()
			continue
		}
		var m metadata
		if resp.StatusCode != 200 {
			resp.Body.Close()
			return m, fmt.Errorf("registry: %s", resp.Status)
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&m)
		resp.Body.Close()
		if err != nil {
			return m, err
		}
		if tag != "latest" && m.Version != tag {
			return m, fmt.Errorf("unexpected registry version %q", m.Version)
		}
		if !strings.HasPrefix(m.Dist.Tarball, "https://registry.npmjs.org/") {
			return m, fmt.Errorf("invalid npm tarball URL")
		}
		return m, nil
	}
	return metadata{}, fmt.Errorf("no compatible Linux %s package for %s %s; select a supported version on the host", arch, profile.ID, version)
}

func unpack(archive, dir string, distribution agent.Distribution, arch string) (map[string]string, error) {
	target := "aarch64-unknown-linux-musl"
	if arch == "x64" {
		target = "x86_64-unknown-linux-musl"
	}
	names := make(map[string]string)
	for _, file := range distribution.Files {
		names[strings.ReplaceAll(file.Source, "{target}", target)] = file.Binary
	}
	f, err := os.Open(archive)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)

	sums := map[string]string{}
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		name, ok := names[header.Name]
		if !ok {
			continue
		}
		if header.Typeflag != tar.TypeReg || header.Size < 1 || header.Size > 1<<30 {
			return nil, fmt.Errorf("invalid package member %q", header.Name)
		}
		out, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0755)
		if err != nil {
			return nil, err
		}
		h := sha256.New()
		_, err = io.Copy(io.MultiWriter(out, h), tr)
		closeErr := out.Close()
		if err != nil {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
		sums[name] = hex.EncodeToString(h.Sum(nil))
	}
	for _, file := range distribution.Files {
		if !file.Optional && sums[file.Binary] == "" {
			return nil, fmt.Errorf("package missing executable %s", file.Binary)
		}
	}
	return sums, nil
}

type cachedAgent struct {
	Recipe    string
	Directory string
	Files     map[string]string
}

func (c cachedAgent) valid(parent, id string) bool {
	if !strings.HasPrefix(c.Directory, "pkg-") || filepath.Base(c.Directory) != c.Directory || c.Files[id] == "" {
		return false
	}
	bin := filepath.Join(parent, c.Directory, "bin")
	entries, err := os.ReadDir(bin)
	if err != nil || len(entries) != len(c.Files) {
		return false
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !Verified(filepath.Join(bin, e.Name()), c.Files[e.Name()]) {
			return false
		}
	}
	return true
}

// Agent prepares the selected host version. Local guest builds can explicitly
// request latest when provisioning an agent that is absent from the host.
func Agent(id string, allowMissing bool) (string, error) {
	reg, err := agent.LoadDefaultRegistry()
	if err != nil {
		return "", err
	}
	profile, err := reg.Get(id)
	if err != nil {
		return "", err
	}
	version, err := hostVersion(profile)
	if err != nil {
		if !allowMissing || !errors.Is(err, exec.ErrNotFound) {
			return "", err
		}
		version = "latest"
	}
	parent, err := agentRoot(profile)
	if err != nil {
		return "", err
	}
	return prepareVersion(parent, profile, version, nil)
}

func hostVersion(profile agent.AgentProfile) (string, error) {
	exe, err := exec.LookPath(profile.Binary)
	if err != nil {
		return "", fmt.Errorf("locate host %s: %w", profile.ID, err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--version")
	cmd.Dir = home
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("read %s version: %w", profile.ID, err)
	}
	version := versionPattern.FindString(string(output))
	if version == "" {
		return "", fmt.Errorf("cannot parse host %s version", profile.ID)
	}
	return version, nil
}

func packageArch() string {
	if runtime.GOARCH == "amd64" {
		return "x64"
	}
	return runtime.GOARCH
}

func agentRoot(profile agent.AgentProfile) (string, error) {
	cache, err := Cache()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "agents", profile.ID, packageArch()), nil
}

func prepareVersion(root string, profile agent.AgentProfile, version string, status func(string)) (string, error) {
	id, arch := profile.ID, packageArch()
	if version == "latest" && profile.Distribution.VersionPackage != "" {
		resp, err := client.Get("https://registry.npmjs.org/" + profile.Distribution.VersionPackage + "/latest")
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("registry: %s", resp.Status)
		}
		var m metadata
		if err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&m); err != nil {
			return "", err
		}
		if m.Version == "" || versionPattern.FindString(m.Version) != m.Version {
			return "", fmt.Errorf("invalid upstream version for %s", id)
		}
		version = m.Version
	}
	parent := filepath.Join(root, version)
	unlock, err := Lock(parent)
	if err != nil {
		return "", err
	}
	defer unlock()
	recipeJSON, err := json.Marshal(profile.Distribution)
	if err != nil {
		return "", err
	}
	recipe := fmt.Sprintf("%x", sha256.Sum256(recipeJSON))
	index := filepath.Join(parent, "current.json")
	data, _ := os.ReadFile(index)
	var cached cachedAgent
	if version != "latest" && json.Unmarshal(data, &cached) == nil && cached.Recipe == recipe && cached.valid(parent, profile.Binary) {
		return filepath.Join(parent, cached.Directory), nil
	}
	m, err := resolve(profile, version, arch)
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(m.Dist.Integrity, "sha512-"))
	if err != nil || len(raw) != sha512.Size || !strings.HasPrefix(m.Dist.Integrity, "sha512-") {
		return "", fmt.Errorf("missing SHA-512 integrity for %s", id)
	}
	dir, err := os.MkdirTemp(parent, "pkg-"+hex.EncodeToString(raw[:8])+"-")
	if err != nil {
		return "", err
	}
	keep := false
	defer func() {
		if !keep {
			os.RemoveAll(dir)
		}
	}()
	archive := filepath.Join(dir, "package.tgz")
	dlPrefix := fmt.Sprintf("Downloading %s %s", id, version)
	if status != nil {
		status(dlPrefix)
	}
	var onProgress func(written, total int64)
	if status != nil {
		onProgress = func(written, total int64) {
			status(FormatDownload(dlPrefix, written, total))
		}
	}
	if err = DownloadWithProgress(m.Dist.Tarball, archive, sha512.New(), hex.EncodeToString(raw), 0600, onProgress); err != nil {
		return "", err
	}
	if status != nil {
		status(fmt.Sprintf("Unpacking %s %s", id, version))
	}
	bin := filepath.Join(dir, "bin")
	if err = os.Mkdir(bin, 0755); err != nil {
		return "", err
	}
	sums, err := unpack(archive, bin, profile.Distribution, arch)
	if err != nil {
		return "", err
	}
	if err = os.Remove(archive); err != nil {
		return "", err
	}
	data, err = json.Marshal(cachedAgent{Recipe: recipe, Directory: filepath.Base(dir), Files: sums})
	if err != nil {
		return "", err
	}
	if err = os.WriteFile(index+".tmp", data, 0600); err != nil {
		return "", err
	}
	if err = os.Rename(index+".tmp", index); err != nil {
		return "", err
	}
	keep = true
	prunePackageDirs(parent, filepath.Base(dir))
	return dir, nil
}

func prunePackageDirs(parent, keepPkg string) {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "pkg-") && e.Name() != keepPkg {
			_ = os.RemoveAll(filepath.Join(parent, e.Name()))
		}
	}
}
