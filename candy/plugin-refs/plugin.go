// Package refs is the refs plugin candy — the swappable remote-repo FETCH BACKEND (P7). It serves
// the cache-miss DOWNLOAD via kit.RefsDownloader: the host resolves the registered refs provider to
// a kit.RefsDownloader and dispatches every remote-repo fetch through it, so an alternative refs
// plugin can serve a different backend (OCI/S3-hosted candies) by registering a different
// RefsDownloader. The DEFAULT (this candy) fetches via git through the shared sdk/kit primitives —
// the ONE copy of the git fetch (R3), the way candy/plugin-loader is the config front-end.
//
// The host keeps the fetch ORCHESTRATION (local-override resolution, cache-hit short-circuit, the
// post-fetch schema auto-migration via command:migrate); this plugin owns only the pluggable
// backend that turns a (repoPath, version) into a populated local cache tree. A compiled-in plugin
// candy is a SEPARATE Go module importing only sdk (never charly core), and the fetch runs deep in
// config loading — the compiled-in command:migrate already invokes at that point with no bootstrap
// cycle, so registering this at init() before the first load is likewise cycle-free.
//
// PLACEMENT — COMPILED-IN (in the embedded compiled_plugins:): the refs backend must ALWAYS resolve;
// every remote-candy fetch reaches it. It serves the `resolve` row of `kind:refs` on the one
// method-table service, so the host and a peer plugin call it the same way.
package refs

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"os"

	"github.com/opencharly/sdk"
	"github.com/opencharly/sdk/kit"
	"github.com/opencharly/sdk/storekit"
	pb "github.com/opencharly/spec/proto"
	"github.com/opencharly/spec/spec"
)

//go:embed schema/*.cue
var schemaFS embed.FS

// NewMeta advertises the `refs` kind word plus this plugin's OWN self-contained CUE schema
// (schema/refs.cue) served over Describe — there is NO schema-less plugin. The node body is the
// wire input of one download (spec.RefsDownloadInput), not an authored value, so no input def is
// served for it.
func NewMeta() *sdk.Meta {
	return sdk.NewMeta([]sdk.ProvidedCapability{
		{Class: "kind", Word: "refs"},
	}, schemaFS)
}

// server serves the `resolve` row of the `kind:refs` key. The embedded sdk.Meta answers `describe`
// and, through pb.UnimplementedCharlyServer, refuses every row this backend does not serve.
// The downloader is the default git backend; an alternative refs plugin serves the same row over a
// different one (OCI/S3).
type server struct {
	*sdk.Meta
	downloader kit.RefsDownloader
}

// NewServer is the plugin's CharlyServer: the one constructor a per-plugin entrypoint passes to
// transport.Main, and the one the charly-lib registry names for this compiled-in plugin.
func NewServer() pb.CharlyServer { return server{NewMeta(), kit.DefaultDownloader{}} }

// Resolve turns a (repo_path, version) into a populated local cache directory. It is the wire face
// of the backend: the fetch ORCHESTRATION lives in the loader, which has already resolved local
// overrides and checked the cache, so a backend only ever sees a genuine miss. The node body is
// the download input; the resolved value is `{dir}` and its digest is the sha256 of exactly those
// bytes.
func (s server) Resolve(_ context.Context, in *pb.ResolveInput) (*pb.ResolveOutput, error) {
	var node spec.NodeInput
	if len(in.GetResolve()) > 0 {
		if err := json.Unmarshal(in.GetResolve(), &node); err != nil {
			return nil, fmt.Errorf("refs: decode node: %w", err)
		}
	}
	raw, err := json.Marshal(node.Body)
	if err != nil {
		return nil, fmt.Errorf("refs: marshal body: %w", err)
	}
	var req spec.RefsDownloadInput
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, fmt.Errorf("refs: decode download input: %w", err)
	}
	if req.RepoPath == "" || req.Version == "" {
		return nil, fmt.Errorf("refs: download needs both repo_path and version (got %q@%q)", req.RepoPath, req.Version)
	}
	dir, err := s.downloader.Download(req.RepoPath, req.Version)
	if err != nil {
		return nil, err
	}
	valueJSON, err := json.Marshal(spec.RefsDownloadReply{Dir: dir})
	if err != nil {
		return nil, fmt.Errorf("refs: marshal reply: %w", err)
	}
	var carried spec.Opaque
	if err := json.Unmarshal(valueJSON, &carried); err != nil {
		return nil, fmt.Errorf("refs: decode reply: %w", err)
	}
	// The digest is the content address of the value exactly as it travels inside #ResolveOutput:
	// encoding/json sorts a map's keys, so the value's own marshal and its bytes there are the same.
	carriedJSON, err := json.Marshal(carried)
	if err != nil {
		return nil, fmt.Errorf("refs: marshal value: %w", err)
	}
	digest, err := storekit.DigestOf(carriedJSON)
	if err != nil {
		return nil, fmt.Errorf("refs: digest value: %w", err)
	}
	out, err := json.Marshal(spec.ResolveOutput{Value: carried, Digest: spec.Digest(digest)})
	if err != nil {
		return nil, fmt.Errorf("refs: marshal output: %w", err)
	}
	return &pb.ResolveOutput{Resolve: out}, nil
}

// CLIMain is this plugin's command mode: a backend serves rows over the method-table service and has
// no command of its own, so it refuses loudly rather than reporting success for work it never did.
func CLIMain(args []string) int {
	fmt.Fprintf(os.Stderr, "plugin-refs: no command mode (asked with %v); the backend serves the `resolve` row\n", args)
	return 2
}
