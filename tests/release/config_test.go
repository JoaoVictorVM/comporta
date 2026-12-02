// Package release checks the release configuration and the files a release
// publishes, without publishing anything.
package release

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/JoaoVictorVM/comporta/internal/qualitygate"
)

const root = "../.."

func readYAML(t *testing.T, path string, v any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, path))
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(data, v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

type goreleaser struct {
	Builds []struct {
		ID           string   `yaml:"id"`
		Main         string   `yaml:"main"`
		Env          []string `yaml:"env"`
		Flags        []string `yaml:"flags"`
		Ldflags      []string `yaml:"ldflags"`
		ModTimestamp string   `yaml:"mod_timestamp"`
		Goos         []string `yaml:"goos"`
		Goarch       []string `yaml:"goarch"`
	} `yaml:"builds"`
	Archives []struct {
		NameTemplate    string   `yaml:"name_template"`
		Formats         []string `yaml:"formats"`
		FormatOverrides []struct {
			Goos    string   `yaml:"goos"`
			Formats []string `yaml:"formats"`
		} `yaml:"format_overrides"`
		Files []struct {
			Src string `yaml:"src"`
		} `yaml:"files"`
	} `yaml:"archives"`
	Checksum struct {
		NameTemplate string `yaml:"name_template"`
		Algorithm    string `yaml:"algorithm"`
	} `yaml:"checksum"`
	SBOMs []struct {
		Artifacts string   `yaml:"artifacts"`
		Documents []string `yaml:"documents"`
	} `yaml:"sboms"`
}

func TestGoReleaserTargets(t *testing.T) {
	var g goreleaser
	readYAML(t, ".goreleaser.yaml", &g)
	if len(g.Builds) != 1 {
		t.Fatalf("%d builds, expected only the comporta binary", len(g.Builds))
	}
	b := g.Builds[0]
	if b.Main != "./cmd/comporta" {
		t.Fatalf("main = %q: internal tools such as qualitygate must not be released", b.Main)
	}
	var targets []string
	for _, goos := range b.Goos {
		for _, arch := range b.Goarch {
			targets = append(targets, goos+"/"+arch)
		}
	}
	sort.Strings(targets)
	var want []string
	for _, tt := range qualitygate.ReleaseTargets {
		want = append(want, tt.OS+"/"+tt.Arch)
	}
	sort.Strings(want)
	if strings.Join(targets, ",") != strings.Join(want, ",") {
		t.Fatalf("targets %v, want %v", targets, want)
	}
	if !contains(b.Env, "CGO_ENABLED=0") || !contains(b.Flags, "-trimpath") || b.ModTimestamp != "{{ .CommitTimestamp }}" {
		t.Fatalf("build is not reproducible: env %v flags %v mod_timestamp %q", b.Env, b.Flags, b.ModTimestamp)
	}
	if len(b.Ldflags) != 1 || !strings.Contains(b.Ldflags[0], "-buildid=") {
		t.Fatalf("ldflags %v must clear the build ID", b.Ldflags)
	}
	if len(g.Archives) != 1 {
		t.Fatal("expected one archive definition")
	}
	a := g.Archives[0]
	if a.NameTemplate != "comporta_{{ .Version }}_{{ .Os }}_{{ .Arch }}" || strings.Join(a.Formats, ",") != "tar.gz" {
		t.Fatalf("archive name %q formats %v", a.NameTemplate, a.Formats)
	}
	if len(a.FormatOverrides) != 1 || a.FormatOverrides[0].Goos != "windows" || strings.Join(a.FormatOverrides[0].Formats, ",") != "zip" {
		t.Fatalf("windows must use zip: %+v", a.FormatOverrides)
	}
	if len(a.Files) != 1 || a.Files[0].Src != "README.md" {
		t.Fatalf("archives carry %+v; only the binary and the README belong there", a.Files)
	}
	if g.Checksum.Algorithm != "sha256" || g.Checksum.NameTemplate != "comporta_{{ .Version }}_checksums.txt" {
		t.Fatalf("checksum %+v", g.Checksum)
	}
	if len(g.SBOMs) != 1 || g.SBOMs[0].Artifacts != "archive" || len(g.SBOMs[0].Documents) != 1 || !strings.HasSuffix(g.SBOMs[0].Documents[0], ".spdx.json") {
		t.Fatalf("one SPDX SBOM per archive expected: %+v", g.SBOMs)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func sampleManifest() *qualitygate.Manifest {
	sums := map[string]string{}
	for _, tt := range qualitygate.ReleaseTargets {
		sums[qualitygate.ArchiveName("0.6.0", tt.OS, tt.Arch)] = strings.Repeat("a", 64)
	}
	m, err := qualitygate.BuildManifest("0.6.0", strings.Repeat("0", 40), "o/comporta/.github/workflows/release.yml@refs/tags/v0.6.0", sums,
		qualitygate.ManifestImage{Repository: "ghcr.io/example/comporta", Digest: "sha256:" + strings.Repeat("b", 64), Platforms: qualitygate.ImagePlatforms})
	if err != nil {
		panic(err)
	}
	return m
}

func TestManifestRequiresSixArtifacts(t *testing.T) {
	m := sampleManifest()
	if err := qualitygate.ValidateManifest(m); err != nil {
		t.Fatal(err)
	}
	if len(m.Artifacts) != 6 || m.Artifacts[0].Name != "comporta_0.6.0_darwin_amd64.tar.gz" {
		t.Fatalf("artifacts = %+v", m.Artifacts)
	}
	short := sampleManifest()
	short.Artifacts = short.Artifacts[:5]
	if qualitygate.ValidateManifest(short) == nil {
		t.Fatal("a manifest with five archives was accepted")
	}
	dup := sampleManifest()
	dup.Artifacts[5] = dup.Artifacts[0]
	if qualitygate.ValidateManifest(dup) == nil {
		t.Fatal("a duplicated platform was accepted")
	}
	for name, mutate := range map[string]func(*qualitygate.Manifest){
		"prefixed version":  func(m *qualitygate.Manifest) { m.Version = "v0.6.0" },
		"short commit":      func(m *qualitygate.Manifest) { m.Commit = "0123456" },
		"no workflow":       func(m *qualitygate.Manifest) { m.GeneratedFrom = "" },
		"uppercase digest":  func(m *qualitygate.Manifest) { m.Artifacts[0].SHA256 = strings.Repeat("A", 64) },
		"wrong sbom":        func(m *qualitygate.Manifest) { m.Artifacts[1].SBOM = "x.spdx.json" },
		"wrong bundle":      func(m *qualitygate.Manifest) { m.Artifacts[2].SigstoreBundle = "x.sig" },
		"renamed archive":   func(m *qualitygate.Manifest) { m.Artifacts[3].Name = "comporta_linux.tar.gz" },
		"foreign platform":  func(m *qualitygate.Manifest) { m.Artifacts[4].OS = "freebsd" },
		"docker hub image":  func(m *qualitygate.Manifest) { m.Image.Repository = "docker.io/example/comporta" },
		"empty image owner": func(m *qualitygate.Manifest) { m.Image.Repository = "ghcr.io//comporta" },
	} {
		m := sampleManifest()
		mutate(m)
		if qualitygate.ValidateManifest(m) == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	if _, err := qualitygate.BuildManifest("0.6.0", strings.Repeat("0", 40), "w", map[string]string{}, qualitygate.ManifestImage{}); err == nil {
		t.Fatal("a manifest without checksums was built")
	}
}

func TestImagePlatformsAndDigest(t *testing.T) {
	for name, mutate := range map[string]func(*qualitygate.Manifest){
		"tag instead of digest": func(m *qualitygate.Manifest) { m.Image.Digest = "0.6.0" },
		"short digest":          func(m *qualitygate.Manifest) { m.Image.Digest = "sha256:abc" },
		"one platform":          func(m *qualitygate.Manifest) { m.Image.Platforms = []string{"linux/amd64"} },
		"extra platform":        func(m *qualitygate.Manifest) { m.Image.Platforms = append(m.Image.Platforms, "linux/arm/v7") },
	} {
		m := sampleManifest()
		mutate(m)
		if qualitygate.ValidateManifest(m) == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
	// The workflow builds the release target for exactly these platforms,
	// pushes by digest and signs and attests the digest, never a tag.
	data, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{
		"platforms: linux/amd64,linux/arm64",
		"target: release",
		"push-by-digest=true",
		`cosign sign --yes "$REF"`,
		"REF: ${{ needs.preflight.outputs.image }}@${{ needs.image.outputs.digest }}",
		"subject-digest: ${{ needs.image.outputs.digest }}",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("release workflow lacks %q", want)
		}
	}
	dockerfile, err := os.ReadFile(filepath.Join(root, "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(dockerfile), "AS release") || !strings.Contains(string(dockerfile), "release-bin/linux_${TARGETARCH}/comporta") {
		t.Fatal("the release image must carry the binary of the signed archive")
	}
	if !strings.Contains(string(dockerfile), "gcr.io/distroless/static-debian12:nonroot@sha256:") {
		t.Fatal("the release image must stay on the pinned distroless base")
	}
}
