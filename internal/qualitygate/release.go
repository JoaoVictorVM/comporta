package qualitygate

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// ReleaseTargets are the six archives every release publishes.
var ReleaseTargets = []struct{ OS, Arch string }{
	{"darwin", "amd64"}, {"darwin", "arm64"},
	{"linux", "amd64"}, {"linux", "arm64"},
	{"windows", "amd64"}, {"windows", "arm64"},
}

// ImagePlatforms are the platforms of the published image manifest list.
var ImagePlatforms = []string{"linux/amd64", "linux/arm64"}

var (
	versionPattern = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-[0-9A-Za-z.-]+)?$`)
	commitPattern  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	sha256Pattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	digestPattern  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	imagePattern   = regexp.MustCompile(`^ghcr\.io/[a-z0-9][a-z0-9-]*/comporta$`)
)

// Manifest relates every published file to its platform, digest, SBOM and
// signature bundle, and the image to its manifest digest. It complements the
// checksums and the signatures; it never replaces their verification.
type Manifest struct {
	Version       string             `json:"version"`
	Commit        string             `json:"commit"`
	GeneratedFrom string             `json:"generated_from"`
	Artifacts     []ManifestArtifact `json:"artifacts"`
	Image         ManifestImage      `json:"image"`
}

// ManifestArtifact is one release archive.
type ManifestArtifact struct {
	Name           string `json:"name"`
	OS             string `json:"os"`
	Arch           string `json:"arch"`
	SHA256         string `json:"sha256"`
	SBOM           string `json:"sbom"`
	SigstoreBundle string `json:"sigstore_bundle"`
}

// ManifestImage is the multi-architecture image, always by digest.
type ManifestImage struct {
	Repository string   `json:"repository"`
	Digest     string   `json:"digest"`
	Platforms  []string `json:"platforms"`
}

// ArchiveName is the published name of one archive.
func ArchiveName(version, goos, arch string) string {
	ext := ".tar.gz"
	if goos == "windows" {
		ext = ".zip"
	}
	return fmt.Sprintf("comporta_%s_%s_%s%s", version, goos, arch, ext)
}

// SBOMName is the SPDX document of one archive.
func SBOMName(version, goos, arch string) string {
	return fmt.Sprintf("comporta_%s_%s_%s.spdx.json", version, goos, arch)
}

// ChecksumsName is the SHA-256 list of one release.
func ChecksumsName(version string) string { return fmt.Sprintf("comporta_%s_checksums.txt", version) }

// ParseChecksums reads "<sha256>  <name>" lines.
func ParseChecksums(r io.Reader) (map[string]string, error) {
	out := map[string]string{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 || !sha256Pattern.MatchString(fields[0]) {
			return nil, fmt.Errorf("invalid checksum line %q", line)
		}
		name := strings.TrimPrefix(fields[1], "*")
		if strings.ContainsAny(name, `/\`) {
			return nil, fmt.Errorf("checksum name %q has a path", name)
		}
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("checksum for %s listed twice", name)
		}
		out[name] = fields[0]
	}
	return out, sc.Err()
}

// BuildManifest assembles the manifest from the checksums of the archives.
func BuildManifest(version, commit, workflow string, checksums map[string]string, image ManifestImage) (*Manifest, error) {
	m := &Manifest{Version: version, Commit: commit, GeneratedFrom: workflow, Image: image}
	for _, t := range ReleaseTargets {
		name := ArchiveName(version, t.OS, t.Arch)
		sum, ok := checksums[name]
		if !ok {
			return nil, fmt.Errorf("no checksum for %s", name)
		}
		m.Artifacts = append(m.Artifacts, ManifestArtifact{
			Name: name, OS: t.OS, Arch: t.Arch, SHA256: sum,
			SBOM: SBOMName(version, t.OS, t.Arch), SigstoreBundle: name + ".sigstore.json",
		})
	}
	sort.Slice(m.Artifacts, func(i, j int) bool { return m.Artifacts[i].Name < m.Artifacts[j].Name })
	return m, ValidateManifest(m)
}

// ValidateManifest refuses an incomplete or inconsistent manifest: exactly the
// six targets with their names, digests, SBOMs and bundles, and an image
// identified by the digest of a manifest list with exactly two platforms.
func ValidateManifest(m *Manifest) error {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if !versionPattern.MatchString(m.Version) {
		add("version %q is not semantic without the v prefix", m.Version)
	}
	if !commitPattern.MatchString(m.Commit) {
		add("commit %q is not a full SHA", m.Commit)
	}
	if m.GeneratedFrom == "" {
		add("generated_from is empty")
	}
	want := map[string]bool{}
	for _, t := range ReleaseTargets {
		want[t.OS+"/"+t.Arch] = true
	}
	if len(m.Artifacts) != len(ReleaseTargets) {
		add("%d artifacts, expected %d", len(m.Artifacts), len(ReleaseTargets))
	}
	seen := map[string]bool{}
	for _, a := range m.Artifacts {
		key := a.OS + "/" + a.Arch
		if !want[key] {
			add("unexpected platform %s", key)
			continue
		}
		if seen[key] {
			add("platform %s listed twice", key)
		}
		seen[key] = true
		if a.Name != ArchiveName(m.Version, a.OS, a.Arch) {
			add("%s: name %q", key, a.Name)
		}
		if !sha256Pattern.MatchString(a.SHA256) {
			add("%s: sha256 %q", key, a.SHA256)
		}
		if a.SBOM != SBOMName(m.Version, a.OS, a.Arch) {
			add("%s: sbom %q", key, a.SBOM)
		}
		if a.SigstoreBundle != a.Name+".sigstore.json" {
			add("%s: sigstore bundle %q", key, a.SigstoreBundle)
		}
	}
	if !imagePattern.MatchString(m.Image.Repository) {
		add("image repository %q", m.Image.Repository)
	}
	if !digestPattern.MatchString(m.Image.Digest) {
		add("image digest %q is not a sha256 digest", m.Image.Digest)
	}
	platforms := append([]string(nil), m.Image.Platforms...)
	sort.Strings(platforms)
	if strings.Join(platforms, ",") != strings.Join(ImagePlatforms, ",") {
		add("image platforms %v, expected %v", m.Image.Platforms, ImagePlatforms)
	}
	if len(problems) > 0 {
		return fmt.Errorf("invalid release manifest: %s", strings.Join(problems, "; "))
	}
	return nil
}

// CheckReleaseDir verifies that every file the manifest names is present in
// dir and that each archive matches its checksum line.
func CheckReleaseDir(m *Manifest, dir string, checksums map[string]string) error {
	if err := ValidateManifest(m); err != nil {
		return err
	}
	var missing []string
	for _, a := range m.Artifacts {
		if checksums[a.Name] != a.SHA256 {
			missing = append(missing, a.Name+" (checksum differs)")
		}
		for _, name := range []string{a.Name, a.SBOM, a.SigstoreBundle, a.SBOM + ".sigstore.json"} {
			if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
				missing = append(missing, name)
			}
		}
	}
	for _, name := range []string{ChecksumsName(m.Version), ChecksumsName(m.Version) + ".sigstore.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("release is incomplete: %s", strings.Join(missing, ", "))
	}
	return nil
}

// EncodeManifest writes the manifest as stable, indented JSON.
func EncodeManifest(m *Manifest) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// DecodeManifest reads a manifest, refusing unknown fields.
func DecodeManifest(r io.Reader) (*Manifest, error) {
	var m Manifest
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	return &m, ValidateManifest(&m)
}
