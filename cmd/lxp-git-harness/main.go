// Command lxp-git-harness exercises experimental git@v1 distributions through
// the public Go Engine API. It is not part of the Production CLI surface.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	gitprovider "github.com/loop-exchange-protocol/go-provider-git"
	"github.com/loop-exchange-protocol/go-sdk/pkg/engine"
)

const sessionID = "harness"

type stringList []string

func (s *stringList) String() string { return fmt.Sprint([]string(*s)) }
func (s *stringList) Set(value string) error {
	*s = append(*s, value)
	return nil
}

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "lxp-git-harness: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return usage(stderr)
	}
	switch args[0] {
	case "capture":
		return capture(ctx, args[1:], stdout, stderr)
	case "import":
		return importArtifact(ctx, args[1:], stdout, stderr)
	case "help", "-h", "--help":
		return usage(stderr)
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func capture(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("capture", flag.ContinueOnError)
	fs.SetOutput(stderr)
	workspace := fs.String("workspace", "", "existing workspace containing clean Git repositories")
	referenceOut := fs.String("reference-out", "", "reference .lxpz output")
	mirroredOut := fs.String("mirrored-out", "", "mirrored .lxpz output")
	var components stringList
	fs.Var(&components, "component", "workspace-relative Git Component root; repeat for every Component")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *workspace == "" || *referenceOut == "" || *mirroredOut == "" || len(components) == 0 {
		return fmt.Errorf("capture requires --workspace, --reference-out, --mirrored-out, and at least one --component")
	}
	absWorkspace, err := filepath.Abs(*workspace)
	if err != nil {
		return err
	}
	root := filepath.Join(absWorkspace, ".lxp")
	e := newHarnessEngine(root)
	if _, err := e.InitAt(ctx, sessionID, absWorkspace); err != nil {
		return err
	}
	if _, err := e.Add(sessionID, components); err != nil {
		return err
	}
	for _, item := range []struct {
		distribution string
		out          string
	}{
		{distribution: "reference", out: *referenceOut},
		{distribution: "mirrored", out: *mirroredOut},
	} {
		out, err := filepath.Abs(item.out)
		if err != nil {
			return err
		}
		written, err := e.Export(ctx, engine.ExportOptions{SessionID: sessionID, Out: out, Namespace: "harness", Name: "spring-ai-mcp", Version: item.distribution, Distribution: item.distribution})
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "%s: %s\n", item.distribution, written)
	}
	return nil
}

func importArtifact(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(stderr)
	artifact := fs.String("artifact", "", "input .lxpz Artifact")
	workdir := fs.String("workdir", "", "new import target")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *artifact == "" || *workdir == "" {
		return fmt.Errorf("import requires --artifact and --workdir")
	}
	absArtifact, err := filepath.Abs(*artifact)
	if err != nil {
		return err
	}
	absWorkdir, err := filepath.Abs(*workdir)
	if err != nil {
		return err
	}
	e := newHarnessEngine(filepath.Join(absWorkdir, ".lxp"))
	plans, err := e.PlanBundle(ctx, absArtifact)
	if err != nil {
		return err
	}
	for _, plan := range plans {
		fmt.Fprintf(stdout, "plan %s (%s@%s):\n", plan.Component, plan.Provider, plan.Contract)
		for _, action := range plan.Actions {
			fmt.Fprintf(stdout, "  - %s\n", action)
		}
	}
	instance, err := e.ImportBundle(ctx, engine.BundleImportOptions{Bundle: absArtifact, SessionID: sessionID, Workdir: absWorkdir})
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "imported: %s\ncomponents: %d\n", instance.Paths.Workdir, len(instance.Components))
	return nil
}

func newHarnessEngine(root string) *engine.Engine {
	return engine.New(root, gitprovider.New(filepath.Join(root, "provider-store", "git")))
}

func usage(out io.Writer) error {
	_, err := fmt.Fprintln(out, `Experimental git@v1 distribution Harness (not the Production CLI).

Usage:
  lxp-git-harness capture --workspace DIR --component PATH... --reference-out FILE.lxpz --mirrored-out FILE.lxpz
  lxp-git-harness import --artifact FILE.lxpz --workdir NEW_DIR`)
	return err
}
