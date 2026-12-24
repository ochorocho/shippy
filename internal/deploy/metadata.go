package deploy

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"github.com/ochorocho/shippy/internal/ssh"
)

const metadataFileName = ".shippy-release.json"

// ReleaseMetadata contains metadata about a deployment release
type ReleaseMetadata struct {
	Release string `json:"release,omitempty"`
	Host    string `json:"host,omitempty"`

	GitCommit        string `json:"git_commit,omitempty"` // short hash, shown by rollback
	GitCommitFull    string `json:"git_commit_full,omitempty"`
	GitTag           string `json:"git_tag,omitempty"`
	GitDescribe      string `json:"git_describe,omitempty"`
	GitBranch        string `json:"git_branch,omitempty"`
	GitDirty         *bool  `json:"git_dirty,omitempty"`
	GitCommitDate    string `json:"git_commit_date,omitempty"`
	GitCommitMessage string `json:"git_commit_message,omitempty"`

	CIPipelineURL string `json:"ci_pipeline_url,omitempty"`

	DeployedAt    time.Time `json:"deployed_at"`
	DeployedBy    string    `json:"deployed_by,omitempty"`
	DeployedFrom  string    `json:"deployed_from,omitempty"`
	ShippyVersion string    `json:"shippy_version,omitempty"`
}

// ReleaseContext describes the deployment the metadata is collected for
type ReleaseContext struct {
	Release       string // release directory name
	Host          string // host name from .shippy.yaml
	SourceDir     string // local directory git is queried in
	ShippyVersion string
}

// metadataSources are the local inputs for the metadata, injectable for tests
type metadataSources struct {
	git      func(dir string, args ...string) (string, error)
	getenv   func(key string) string
	hostname func() (string, error)
	username func() string
	now      func() time.Time
}

var localSources = metadataSources{
	git:      gitCommand,
	getenv:   os.Getenv,
	hostname: os.Hostname,
	username: func() string {
		if u, err := user.Current(); err == nil {
			return u.Username
		}
		return ""
	},
	now: time.Now,
}

// CollectReleaseMetadata gathers release metadata from local git and CI
// environment variables. It is best-effort: missing values are left empty.
func CollectReleaseMetadata(rc ReleaseContext) ReleaseMetadata {
	return collectReleaseMetadata(rc, localSources)
}

func collectReleaseMetadata(rc ReleaseContext, src metadataSources) ReleaseMetadata {
	meta := ReleaseMetadata{
		Release:       rc.Release,
		Host:          rc.Host,
		DeployedAt:    src.now().UTC(),
		ShippyVersion: rc.ShippyVersion,
	}

	dir := rc.SourceDir
	if dir == "" {
		dir = "."
	}
	git := func(args ...string) string {
		out, err := src.git(dir, args...)
		if err != nil {
			return ""
		}
		return out
	}

	if out := git("log", "-1", "--format=%H%n%h%n%cI%n%s"); out != "" {
		lines := strings.SplitN(out, "\n", 4)
		for len(lines) < 4 {
			lines = append(lines, "")
		}
		meta.GitCommitFull = lines[0]
		meta.GitCommit = lines[1]
		meta.GitCommitDate = lines[2]
		meta.GitCommitMessage = lines[3]

		meta.GitTag = git("describe", "--tags", "--exact-match", "HEAD")
		meta.GitDescribe = git("describe", "--tags", "--always", "--dirty")
		if branch := git("rev-parse", "--abbrev-ref", "HEAD"); branch != "HEAD" {
			meta.GitBranch = branch // "HEAD" means detached, e.g. a CI checkout
		}
		if status, err := src.git(dir, "status", "--porcelain", "--untracked-files=no"); err == nil {
			dirty := status != ""
			meta.GitDirty = &dirty
		}
		meta.DeployedBy = git("config", "user.name")
	}

	applyCIEnvironment(&meta, src.getenv)

	if meta.DeployedBy == "" {
		meta.DeployedBy = src.username()
	}
	if host, err := src.hostname(); err == nil {
		meta.DeployedFrom = host
	}

	return meta
}

// applyCIEnvironment fills values local git could not provide (no .git
// directory, detached HEAD) from GitHub Actions, GitLab CI or Bitbucket.
func applyCIEnvironment(meta *ReleaseMetadata, getenv func(string) string) {
	first := func(keys ...string) string {
		for _, k := range keys {
			if v := getenv(k); v != "" {
				return v
			}
		}
		return ""
	}

	githubTag, githubBranch := "", getenv("GITHUB_HEAD_REF")
	switch getenv("GITHUB_REF_TYPE") {
	case "tag":
		githubTag = getenv("GITHUB_REF_NAME")
	case "branch":
		if githubBranch == "" {
			githubBranch = getenv("GITHUB_REF_NAME")
		}
	}

	if meta.GitCommitFull == "" {
		meta.GitCommitFull = first("GITHUB_SHA", "CI_COMMIT_SHA", "BITBUCKET_COMMIT")
	}
	if meta.GitCommit == "" && len(meta.GitCommitFull) >= 7 {
		meta.GitCommit = meta.GitCommitFull[:7]
	}
	if meta.GitTag == "" {
		meta.GitTag = first("CI_COMMIT_TAG", "BITBUCKET_TAG")
		if meta.GitTag == "" {
			meta.GitTag = githubTag
		}
	}
	if meta.GitBranch == "" {
		meta.GitBranch = first("CI_COMMIT_BRANCH", "CI_MERGE_REQUEST_SOURCE_BRANCH_NAME", "BITBUCKET_BRANCH")
		if meta.GitBranch == "" {
			meta.GitBranch = githubBranch
		}
	}
	if meta.DeployedBy == "" {
		meta.DeployedBy = first("GITHUB_ACTOR", "GITLAB_USER_LOGIN")
	}

	switch {
	case getenv("CI_PIPELINE_URL") != "":
		meta.CIPipelineURL = getenv("CI_PIPELINE_URL")
	case getenv("GITHUB_RUN_ID") != "" && getenv("GITHUB_REPOSITORY") != "":
		server := getenv("GITHUB_SERVER_URL")
		if server == "" {
			server = "https://github.com"
		}
		meta.CIPipelineURL = fmt.Sprintf("%s/%s/actions/runs/%s", server, getenv("GITHUB_REPOSITORY"), getenv("GITHUB_RUN_ID"))
	}
}

// WriteReleaseMetadata writes the metadata to the release directory on the remote server
func WriteReleaseMetadata(client commandRunner, releasePath string, meta ReleaseMetadata) error {
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal release metadata: %w", err)
	}

	metaPath := filepath.Join(releasePath, metadataFileName)
	cmd := fmt.Sprintf("cat > %s << 'SHIPPY_EOF'\n%s\nSHIPPY_EOF", ssh.Quote(metaPath), string(data))
	if _, err := client.RunCommand(cmd); err != nil {
		return fmt.Errorf("failed to write release metadata: %w", err)
	}

	return nil
}

// ReadReleaseMetadata reads and parses release metadata from a remote release directory
func ReadReleaseMetadata(client commandRunner, releasePath string) (*ReleaseMetadata, error) {
	metaPath := filepath.Join(releasePath, metadataFileName)
	cmd := fmt.Sprintf("cat %s 2>/dev/null", ssh.Quote(metaPath))
	output, err := client.RunCommand(cmd)
	if err != nil {
		return nil, fmt.Errorf("failed to read release metadata: %w", err)
	}

	output = strings.TrimSpace(output)
	if output == "" {
		return nil, fmt.Errorf("empty metadata file")
	}

	var meta ReleaseMetadata
	if err := json.Unmarshal([]byte(output), &meta); err != nil {
		return nil, fmt.Errorf("failed to parse release metadata: %w", err)
	}

	return &meta, nil
}

// gitCommand runs a git command in dir and returns the trimmed output
func gitCommand(dir string, args ...string) (string, error) {
	// #nosec G204 -- "git" is hardcoded; args come from internal callers, never user input
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	output, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(output)), nil
}
