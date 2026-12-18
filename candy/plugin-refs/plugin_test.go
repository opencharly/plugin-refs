package refs

// plugin_test.go — the `resolve` row of `kind:refs`, end to end through the real git backend.
//
// The downloader is the default git one; the remote it fetches is a real repository in a temp
// directory, reached because git itself rewrites the https URL the backend builds
// (url.<base>.insteadOf), so nothing is faked and nothing leaves the machine. The cache is isolated
// per test through CHARLY_CACHE_HOME.

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

// gitFixture creates a repository whose content is one charly.yml at the tag v2026.001.0001 and
// points git's https://github.com/ rewriting at its parent, so a download of "fixture/repo" at that
// tag reaches it.
func gitFixture(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	repo := filepath.Join(root, "fixture", "repo.git")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "charly.yml"), []byte("repo: github.com/fixture/repo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "charly.yml")
	run("commit", "-q", "-m", "fixture")
	run("tag", "v2026.001.0001")

	t.Setenv("CHARLY_CACHE_HOME", filepath.Join(t.TempDir(), "cache"))
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url.file://"+root+"/.insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", "https://github.com/")
}

// resolveCall frames one `resolve` call the way the transport does: the node as #NodeInput JSON with
// the download input as its body.
func resolveCall(t *testing.T, body map[string]any) (*pb.ResolveOutput, error) {
	t.Helper()
	node, err := json.Marshal(map[string]any{"identity": "kind:refs", "body": body, "reference": map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	return NewServer().Resolve(context.Background(), &pb.ResolveInput{Resolve: node})
}

func decodeOutput(t *testing.T, out *pb.ResolveOutput) (dir string, digest string) {
	t.Helper()
	var got struct {
		Value  spec.RefsDownloadReply `json:"value"`
		Digest string                 `json:"digest"`
	}
	if err := json.Unmarshal(out.GetResolve(), &got); err != nil {
		t.Fatalf("decoding the reply: %v", err)
	}
	return got.Value.Dir, got.Digest
}

// A genuine cache miss is fetched through git and answered as the populated cache directory.
func TestResolveDownloadsThroughGit(t *testing.T) {
	gitFixture(t)
	out, err := resolveCall(t, map[string]any{"repo_path": "github.com/fixture/repo", "version": "v2026.001.0001"})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	dir, digest := decodeOutput(t, out)
	if dir == "" {
		t.Fatal("the reply carries no cache directory")
	}
	if _, err := os.Stat(filepath.Join(dir, "charly.yml")); err != nil {
		t.Fatalf("the cache directory %s is not the populated tree: %v", dir, err)
	}
	if !strings.HasPrefix(digest, "sha256:") {
		t.Errorf("the digest %q is not a sha256 content address", digest)
	}
	if !strings.HasPrefix(dir, os.Getenv("CHARLY_CACHE_HOME")) {
		t.Errorf("the tree %s was cached outside the isolated cache %s", dir, os.Getenv("CHARLY_CACHE_HOME"))
	}
}

// The download input is a required pair: each missing half is refused by name, never fetched.
func TestResolveRefusesAnIncompleteInput(t *testing.T) {
	for name, body := range map[string]map[string]any{
		"no repo_path": {"version": "v2026.001.0001"},
		"no version":   {"repo_path": "github.com/fixture/repo"},
		"empty":        {},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := resolveCall(t, body); err == nil || !strings.Contains(err.Error(), "repo_path and version") {
				t.Fatalf("want a refusal naming repo_path and version, got %v", err)
			}
		})
	}
}

// A fetch the backend cannot complete is the resolve row's error, not an empty directory.
func TestResolveReportsAFailedFetch(t *testing.T) {
	gitFixture(t)
	if _, err := resolveCall(t, map[string]any{"repo_path": "github.com/fixture/absent", "version": "v2026.001.0001"}); err == nil {
		t.Fatal("a repository that does not exist was answered without an error")
	}
}

// describe advertises the one kind word this plugin serves.
func TestDescribeAdvertisesKindRefs(t *testing.T) {
	caps, err := NewMeta().Describe(context.Background(), &pb.Empty{})
	if err != nil {
		t.Fatalf("Describe: %v", err)
	}
	var words []string
	for _, c := range caps.GetProvided() {
		words = append(words, c.GetClass()+":"+c.GetWord())
	}
	if len(words) != 1 || words[0] != "kind:refs" {
		t.Fatalf("describe advertises %v, want exactly [kind:refs]", words)
	}
}
