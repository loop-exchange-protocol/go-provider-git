package gitprovider

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/loop-exchange-protocol/lxp/pkg/engine"
	"github.com/loop-exchange-protocol/lxp/pkg/extension"
	"github.com/loop-exchange-protocol/lxp/pkg/helper"
	providerapi "github.com/loop-exchange-protocol/lxp/pkg/provider"
	"github.com/loop-exchange-protocol/lxp/pkg/runtime"
	"github.com/loop-exchange-protocol/lxp/pkg/spec"
)

func TestGitHelperServerProcess(t *testing.T) {
	if len(os.Args) < 2 || os.Args[len(os.Args)-1] != "lxp-helper-server" {
		t.Skip("Helper subprocess entrypoint")
	}
	if err := helper.ServeProvider(func(root string) providerapi.Provider {
		return New(filepath.Join(root, "provider-store", "git"))
	}); err != nil {
		t.Fatal(err)
	}
}

func TestGitHelperEngineRoundTrip(t *testing.T) {
	ctx := context.Background()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	config := extension.Config{
		APIVersion: spec.APIVersion,
		Kind:       "EngineConfig",
		Bindings: []extension.Binding{{
			Kind:     extension.KindProvider,
			Contract: GitContract,
			Implementation: extension.Implementation{
				Source:  "helper",
				Package: GitImplementation,
				Command: []string{executable, "-test.run=^TestGitHelperServerProcess$", "--", "lxp-helper-server"},
			},
		}},
	}
	root := filepath.Join(t.TempDir(), "state")
	workdir := filepath.Join(t.TempDir(), "work")
	repository := filepath.Join(workdir, "source")
	if err := os.MkdirAll(repository, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repository, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repository, "README.md"), []byte("helper round trip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitAll(t, repository, "initial")

	exporter := engine.NewWithConfig(root, config, runtime.NewRegistry())
	defer exporter.Close()
	if _, err := exporter.InitAt(ctx, "work", workdir); err != nil {
		t.Fatal(err)
	}
	if _, err := exporter.AddWithOptionsContext(ctx, "work", []string{"source"}, engine.AddOptions{}); err != nil {
		t.Fatal(err)
	}
	status, err := exporter.StatusContext(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Components) != 1 || status.Components[0] != "source" {
		t.Fatalf("unexpected Helper status: %#v", status)
	}
	bundlePath := filepath.Join(t.TempDir(), "roundtrip.lxpz")
	if _, err := exporter.Export(ctx, engine.ExportOptions{SessionID: "work", Out: bundlePath, Namespace: "test", Name: "helper", Version: "v1", Distribution: "embedded"}); err != nil {
		t.Fatal(err)
	}

	importer := engine.NewWithConfig(filepath.Join(t.TempDir(), "import-state"), config, runtime.NewRegistry())
	defer importer.Close()
	restored := filepath.Join(t.TempDir(), "restored")
	if _, err := importer.ImportBundle(ctx, engine.BundleImportOptions{Bundle: bundlePath, SessionID: "restored", Workdir: restored}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(restored, "source", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "helper round trip\n" {
		t.Fatalf("unexpected restored content %q", data)
	}
}

func TestGitHelperRejectsMismatchedImplementation(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	wrong := GitImplementation
	wrong.Version = "9.9.9"
	provider, err := helper.NewProvider(context.Background(), t.TempDir(), GitContract, extension.Implementation{
		Source: "helper", Package: wrong,
	}, []string{executable, "-test.run=^TestGitHelperServerProcess$", "--", "lxp-helper-server"})
	if provider != nil {
		_ = provider.Close()
	}
	if err == nil {
		t.Fatal("mismatched Helper implementation unexpectedly activated")
	}
}
