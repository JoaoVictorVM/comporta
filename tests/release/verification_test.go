package release

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/JoaoVictorVM/comporta/internal/qualitygate"
)

// fakeRelease writes a complete release directory with synthetic archives and
// returns its manifest and checksums.
func fakeRelease(t *testing.T, version string) (string, *qualitygate.Manifest, map[string]string) {
	t.Helper()
	dir := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var lines []string
	for _, tt := range qualitygate.ReleaseTargets {
		name := qualitygate.ArchiveName(version, tt.OS, tt.Arch)
		content := "archive " + name
		write(name, content)
		sum := sha256.Sum256([]byte(content))
		lines = append(lines, hex.EncodeToString(sum[:])+"  "+name)
		sbom := qualitygate.SBOMName(version, tt.OS, tt.Arch)
		write(sbom, `{"spdxVersion":"SPDX-2.3","name":"`+name+`"}`)
		write(name+".sigstore.json", "{}")
		write(sbom+".sigstore.json", "{}")
	}
	checksums := qualitygate.ChecksumsName(version)
	write(checksums, strings.Join(lines, "\n")+"\n")
	write(checksums+".sigstore.json", "{}")
	f, err := os.Open(filepath.Join(dir, checksums))
	if err != nil {
		t.Fatal(err)
	}
	sums, err := qualitygate.ParseChecksums(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	m, err := qualitygate.BuildManifest(version, strings.Repeat("c", 40), "w", sums,
		qualitygate.ManifestImage{Repository: "ghcr.io/example/comporta", Digest: "sha256:" + strings.Repeat("d", 64), Platforms: qualitygate.ImagePlatforms})
	if err != nil {
		t.Fatal(err)
	}
	return dir, m, sums
}

func TestReleaseSubjectsMatchChecksums(t *testing.T) {
	dir, m, sums := fakeRelease(t, "0.6.0")
	if err := qualitygate.CheckReleaseDir(m, dir, sums); err != nil {
		t.Fatal(err)
	}
	tampered := *m
	tampered.Artifacts = append([]qualitygate.ManifestArtifact(nil), m.Artifacts...)
	tampered.Artifacts[0].SHA256 = strings.Repeat("e", 64)
	if err := qualitygate.CheckReleaseDir(&tampered, dir, sums); err == nil {
		t.Fatal("an archive whose digest differs from the checksum file passed")
	}
	if err := os.Remove(filepath.Join(dir, m.Artifacts[2].SigstoreBundle)); err != nil {
		t.Fatal(err)
	}
	if err := qualitygate.CheckReleaseDir(m, dir, sums); err == nil || !strings.Contains(err.Error(), m.Artifacts[2].SigstoreBundle) {
		t.Fatalf("a missing bundle passed: %v", err)
	}
	for _, bad := range []string{
		"zz  comporta.tar.gz\n",
		strings.Repeat("a", 64) + "  dir/comporta.tar.gz\n",
		strings.Repeat("a", 64) + "  x\n" + strings.Repeat("b", 64) + "  x\n",
	} {
		if _, err := qualitygate.ParseChecksums(strings.NewReader(bad)); err == nil {
			t.Fatalf("checksums %q accepted", bad)
		}
	}
	data, err := qualitygate.EncodeManifest(m)
	if err != nil {
		t.Fatal(err)
	}
	back, err := qualitygate.DecodeManifest(strings.NewReader(string(data)))
	if err != nil || back.Artifacts[5].Name != m.Artifacts[5].Name {
		t.Fatalf("round trip: %v", err)
	}
	if _, err := qualitygate.DecodeManifest(strings.NewReader(strings.Replace(string(data), `"version"`, `"extra": 1, "version"`, 1))); err == nil {
		t.Fatal("a manifest with unknown fields was accepted")
	}
}

func TestSBOMSubjectsMatch(t *testing.T) {
	_, m, _ := fakeRelease(t, "1.2.3-rc.1")
	for _, a := range m.Artifacts {
		base := strings.TrimSuffix(strings.TrimSuffix(a.Name, ".tar.gz"), ".zip")
		if a.SBOM != base+".spdx.json" {
			t.Fatalf("%s pairs with SBOM %s", a.Name, a.SBOM)
		}
	}
	// GoReleaser names each SBOM after its archive without the extension; the
	// manifest and the verification script expect exactly that name.
	var g goreleaser
	readYAML(t, ".goreleaser.yaml", &g)
	doc := g.SBOMs[0].Documents[0]
	if !strings.Contains(doc, `trimsuffix (trimsuffix .ArtifactName ".tar.gz") ".zip"`) {
		t.Fatalf("SBOM document template %q does not derive from the archive name", doc)
	}
	// Provenance covers every archive, and every published file is signed.
	data, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{"release/*.tar.gz", "release/*.zip", `cosign sign-blob --yes --bundle "$file.sigstore.json" "$file"`, "--type spdxjson"} {
		if !strings.Contains(text, want) {
			t.Fatalf("release workflow lacks %q", want)
		}
	}
}

var cosignCommand = regexp.MustCompile(`(?s)cosign (verify-blob|verify-attestation|verify)\b(.*?)(?:\n\n|\n` + "```" + `|$)`)

// TestNoMutableVerificationExamples keeps the published instructions honest:
// every cosign verification names the workflow identity and the issuer, and
// no example verifies an image by a tag.
func TestNoMutableVerificationExamples(t *testing.T) {
	for _, path := range []string{"docs/release-verification.md", "README.md", "scripts/release-verify.sh"} {
		data, err := os.ReadFile(filepath.Join(root, path))
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		matches := cosignCommand.FindAllStringSubmatch(text, -1)
		if len(matches) == 0 {
			t.Fatalf("%s has no cosign verification", path)
		}
		for _, m := range matches {
			cmd := m[0]
			if !strings.Contains(cmd, "--certificate-identity") {
				t.Fatalf("%s: verification without identity:\n%s", path, cmd)
			}
			if !strings.Contains(cmd, "--certificate-oidc-issuer") {
				t.Fatalf("%s: verification without issuer:\n%s", path, cmd)
			}
			if strings.Contains(cmd, "--certificate-identity-regexp '.*") || strings.Contains(cmd, "--certificate-identity-regexp=.*") {
				t.Fatalf("%s: identity pattern accepts anything:\n%s", path, cmd)
			}
		}
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, "cosign verify ") || strings.Contains(line, "gh attestation verify \"oci://") || strings.Contains(line, "docker pull") {
				if strings.Contains(line, ":latest") || (strings.Contains(line, "ghcr.io/") && !strings.Contains(line, "@")) {
					t.Fatalf("%s: image verified by a mutable tag: %s", path, line)
				}
			}
		}
		if strings.Contains(text, "token.actions.githubusercontent.com") && !strings.Contains(text, "https://token.actions.githubusercontent.com") {
			t.Fatalf("%s: issuer without scheme", path)
		}
	}
}
