package main

import (
	"fmt"
	"os"
	"path/filepath"

	gitprovider "github.com/loop-exchange-protocol/provider-git"

	"github.com/loop-exchange-protocol/lxp/pkg/helper"
	"github.com/loop-exchange-protocol/lxp/pkg/provider"
)

func main() {
	err := helper.ServeProvider(func(root string) provider.Provider {
		return gitprovider.New(filepath.Join(root, "provider-store", "git"))
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "lxp-provider-git: %v\n", err)
		os.Exit(1)
	}
}
