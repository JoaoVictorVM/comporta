package qualitygate

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

var (
	fullSHAPattern   = regexp.MustCompile(`^[0-9a-f]{40}$`)
	dockerRefPattern = regexp.MustCompile(`^docker://[^@\s]+@sha256:[0-9a-f]{64}$`)
)

// prWritablePermissions are the scopes a pull request workflow may write.
// CodeQL needs security-events to upload its SARIF; nothing else is allowed.
var prWritablePermissions = map[string]bool{"security-events": true}

type workflowFile struct {
	Name        string
	On          yaml.Node              `yaml:"on"`
	Permissions yaml.Node              `yaml:"permissions"`
	Jobs        map[string]workflowJob `yaml:"jobs"`
}

type workflowJob struct {
	Permissions yaml.Node      `yaml:"permissions"`
	Uses        string         `yaml:"uses"`
	Steps       []workflowStep `yaml:"steps"`
}

type workflowStep struct {
	Uses string `yaml:"uses"`
	Run  string `yaml:"run"`
}

// CheckWorkflowDir checks every workflow file of a directory.
func CheckWorkflowDir(dir string) (*Result, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	res := newResult("workflows", "qualitygate")
	n := 0
	for _, e := range entries {
		if e.IsDir() || !(strings.HasSuffix(e.Name(), ".yml") || strings.HasSuffix(e.Name(), ".yaml")) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name())) // #nosec G304 -- the path is chosen by the operator or the CI step, reading it is the purpose
		if err != nil {
			return nil, err
		}
		CheckWorkflow(res, e.Name(), data)
		n++
	}
	if n == 0 {
		res.fail("no workflow in %s", dir)
	}
	res.detail("%d workflows", n)
	return res, nil
}

// CheckWorkflow appends the findings of one workflow to res: actions pinned by
// full SHA, explicit read-only permissions for pull requests, no checkout of
// pull request code under pull_request_target, and OIDC isolated from jobs that
// check out and run code.
func CheckWorkflow(res *Result, name string, data []byte) {
	var wf workflowFile
	if err := yaml.Unmarshal(data, &wf); err != nil {
		res.fail("%s: invalid YAML: %v", name, err)
		return
	}
	if len(wf.Jobs) == 0 {
		res.fail("%s: no jobs", name)
		return
	}
	events := triggerEvents(&wf.On)
	pr := events["pull_request"] || events["pull_request_target"] || events["workflow_run"]
	if wf.Permissions.Kind == 0 {
		res.fail("%s: top-level permissions must be declared", name)
	}
	top, err := parsePermissions(&wf.Permissions)
	if err != nil {
		res.fail("%s: %v", name, err)
	}
	for scope, level := range top {
		if level == "write" {
			res.fail("%s: top-level permission %s: write, grant it on the job that needs it", name, scope)
		}
	}
	for _, jobName := range sortedKeys(wf.Jobs) {
		job := wf.Jobs[jobName]
		label := name + " job " + jobName
		perms := top
		if job.Permissions.Kind != 0 {
			perms, err = parsePermissions(&job.Permissions)
			if err != nil {
				res.fail("%s: %v", label, err)
			}
		}
		if job.Uses != "" {
			checkUses(res, label, job.Uses)
		}
		checkouts, runs := false, false
		for _, step := range job.Steps {
			if step.Uses != "" {
				checkUses(res, label, step.Uses)
				if isCheckout(step.Uses) {
					checkouts = true
					if events["pull_request_target"] {
						res.fail("%s: checks out code under pull_request_target", label)
					}
				}
			}
			if step.Run != "" {
				runs = true
			}
		}
		writes := writeScopes(perms)
		if pr {
			for _, scope := range writes {
				if !prWritablePermissions[scope] {
					res.fail("%s: %s: write on a pull request workflow", label, scope)
				}
			}
		}
		if perms["id-token"] == "write" && checkouts && runs {
			res.fail("%s: holds an OIDC token while checking out and running code", label)
		}
		if perms["id-token"] == "write" && perms["contents"] == "write" {
			res.fail("%s: OIDC and contents: write must be on separate jobs", label)
		}
	}
}

func isCheckout(uses string) bool {
	return strings.HasPrefix(uses, "actions/checkout@")
}

func checkUses(res *Result, label, uses string) {
	switch {
	case strings.HasPrefix(uses, "./"):
		for _, part := range strings.Split(uses, "/") {
			if part == ".." {
				res.fail("%s: local action %q leaves the repository", label, uses)
			}
		}
	case strings.HasPrefix(uses, "docker://"):
		if !dockerRefPattern.MatchString(uses) {
			res.fail("%s: %q must be pinned by sha256 digest", label, uses)
		}
	default:
		ref, sha, ok := strings.Cut(uses, "@")
		if !ok || strings.Count(ref, "/") < 1 || !fullSHAPattern.MatchString(sha) {
			res.fail("%s: %q must be pinned by a full 40-character commit SHA", label, uses)
		}
	}
}

func triggerEvents(n *yaml.Node) map[string]bool {
	out := map[string]bool{}
	switch n.Kind {
	case yaml.ScalarNode:
		out[n.Value] = true
	case yaml.SequenceNode:
		for _, c := range n.Content {
			out[c.Value] = true
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			out[n.Content[i].Value] = true
		}
	}
	return out
}

// parsePermissions expands the shorthand forms into one level per scope.
func parsePermissions(n *yaml.Node) (map[string]string, error) {
	out := map[string]string{}
	switch n.Kind {
	case 0:
		return out, nil
	case yaml.ScalarNode:
		switch n.Value {
		case "read-all", "":
			return out, nil
		case "write-all":
			for _, s := range []string{"actions", "attestations", "checks", "contents", "deployments", "id-token", "issues", "packages", "pages", "pull-requests", "security-events", "statuses"} {
				out[s] = "write"
			}
			return out, nil
		}
		return nil, fmt.Errorf("unknown permissions %q", n.Value)
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			level := n.Content[i+1].Value
			if level != "read" && level != "write" && level != "none" {
				return nil, fmt.Errorf("unknown permission level %q for %s", level, n.Content[i].Value)
			}
			out[n.Content[i].Value] = level
		}
		return out, nil
	}
	return nil, fmt.Errorf("invalid permissions block")
}

func writeScopes(perms map[string]string) []string {
	var out []string
	for scope, level := range perms {
		if level == "write" {
			out = append(out, scope)
		}
	}
	sort.Strings(out)
	return out
}
