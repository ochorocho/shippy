package deploy

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

var fixedNow = time.Date(2026, 12, 24, 9, 43, 22, 0, time.UTC)

// fakeSources returns sources backed by canned git output and environment.
func fakeSources(git map[string]string, env map[string]string) metadataSources {
	return metadataSources{
		git: func(dir string, args ...string) (string, error) {
			out, ok := git[strings.Join(args, " ")]
			if !ok {
				return "", errors.New("git failed")
			}
			return out, nil
		},
		getenv:   func(k string) string { return env[k] },
		hostname: func() (string, error) { return "laptop", nil },
		username: func() string { return "osuser" },
		now:      func() time.Time { return fixedNow },
	}
}

var cleanTaggedRepo = map[string]string{
	"log -1 --format=%H%n%h%n%cI%n%s":         "0123456789abcdef0123456789abcdef01234567\n0123456\n2026-12-23T10:00:00+01:00\n[TASK] Release v1.2.0",
	"describe --tags --exact-match HEAD":      "v1.2.0",
	"describe --tags --always --dirty":        "v1.2.0",
	"rev-parse --abbrev-ref HEAD":             "main",
	"status --porcelain --untracked-files=no": "",
	"config user.name":                        "Jane Dev",
}

func TestCollectReleaseMetadataFromLocalGit(t *testing.T) {
	rc := ReleaseContext{Release: "20261224094322", Host: "production", ShippyVersion: "0.2.9"}
	meta := collectReleaseMetadata(rc, fakeSources(cleanTaggedRepo, nil))

	want := ReleaseMetadata{
		Release:          "20261224094322",
		Host:             "production",
		GitCommit:        "0123456",
		GitCommitFull:    "0123456789abcdef0123456789abcdef01234567",
		GitTag:           "v1.2.0",
		GitDescribe:      "v1.2.0",
		GitBranch:        "main",
		GitCommitDate:    "2026-12-23T10:00:00+01:00",
		GitCommitMessage: "[TASK] Release v1.2.0",
		DeployedAt:       fixedNow,
		DeployedBy:       "Jane Dev",
		DeployedFrom:     "laptop",
		ShippyVersion:    "0.2.9",
	}
	if meta.GitDirty == nil || *meta.GitDirty {
		t.Errorf("GitDirty = %v, want false", meta.GitDirty)
	}
	meta.GitDirty = nil
	if meta != want {
		t.Errorf("metadata =\n%+v\nwant\n%+v", meta, want)
	}
}

func TestCollectReleaseMetadataMarksLocalChangesDirty(t *testing.T) {
	git := map[string]string{}
	for k, v := range cleanTaggedRepo {
		git[k] = v
	}
	git["status --porcelain --untracked-files=no"] = " M composer.json"

	meta := collectReleaseMetadata(ReleaseContext{}, fakeSources(git, nil))
	if meta.GitDirty == nil || !*meta.GitDirty {
		t.Errorf("GitDirty = %v, want true", meta.GitDirty)
	}
}

func TestCollectReleaseMetadataFallsBackToGitHubActions(t *testing.T) {
	env := map[string]string{
		"GITHUB_SHA":        "fedcba9876543210fedcba9876543210fedcba98",
		"GITHUB_REF_TYPE":   "tag",
		"GITHUB_REF_NAME":   "v2.0.0",
		"GITHUB_ACTOR":      "octocat",
		"GITHUB_SERVER_URL": "https://github.com",
		"GITHUB_REPOSITORY": "acme/site",
		"GITHUB_RUN_ID":     "42",
	}
	meta := collectReleaseMetadata(ReleaseContext{}, fakeSources(nil, env))

	if meta.GitCommitFull != env["GITHUB_SHA"] || meta.GitCommit != "fedcba9" {
		t.Errorf("commit = %q / %q", meta.GitCommit, meta.GitCommitFull)
	}
	if meta.GitTag != "v2.0.0" || meta.GitBranch != "" {
		t.Errorf("tag = %q, branch = %q", meta.GitTag, meta.GitBranch)
	}
	if meta.DeployedBy != "octocat" {
		t.Errorf("DeployedBy = %q, want octocat", meta.DeployedBy)
	}
	if meta.CIPipelineURL != "https://github.com/acme/site/actions/runs/42" {
		t.Errorf("CIPipelineURL = %q", meta.CIPipelineURL)
	}
	if meta.GitDirty != nil {
		t.Errorf("GitDirty = %v, want unknown (nil) without git", *meta.GitDirty)
	}
}

func TestCollectReleaseMetadataTakesBranchFromGitLabOnDetachedHead(t *testing.T) {
	git := map[string]string{}
	for k, v := range cleanTaggedRepo {
		git[k] = v
	}
	git["rev-parse --abbrev-ref HEAD"] = "HEAD"
	env := map[string]string{
		"CI_COMMIT_BRANCH": "release",
		"CI_PIPELINE_URL":  "https://gitlab.example.com/acme/site/-/pipelines/7",
	}

	meta := collectReleaseMetadata(ReleaseContext{}, fakeSources(git, env))
	if meta.GitBranch != "release" {
		t.Errorf("GitBranch = %q, want release", meta.GitBranch)
	}
	if meta.CIPipelineURL != env["CI_PIPELINE_URL"] {
		t.Errorf("CIPipelineURL = %q", meta.CIPipelineURL)
	}
}

func TestCollectReleaseMetadataWithoutGitOrCI(t *testing.T) {
	meta := collectReleaseMetadata(ReleaseContext{Release: "r1"}, fakeSources(nil, nil))

	data, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	want := `{"release":"r1","deployed_at":"2026-12-24T09:43:22Z","deployed_by":"osuser","deployed_from":"laptop"}`
	if got != want {
		t.Errorf("json = %s, want %s", got, want)
	}
}
