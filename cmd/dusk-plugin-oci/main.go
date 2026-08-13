// Command dusk-plugin-oci keeps container images in Dusk.
//
// The host execs it and hands it a unix socket to serve PluginService on. It is
// not useful on its own, and says so rather than starting and waiting.
package main

import (
	"flag"
	"log/slog"
	"os"

	sdk "github.com/NerdsWhoFish/dusk-plugin-sdk/plugin"

	"github.com/NerdsWhoFish/dusk-plugin-oci/internal/serve"
)

// version is set at build time.
var version = "dev"

func main() {
	// A flag covers running this by hand against grpcurl, which is the only way
	// to debug it in isolation. The host sets the environment instead.
	socket := flag.String("socket", "", "unix socket to serve on")
	flag.Parse()

	err := sdk.Run(&serve.Server{Version: version}, sdk.Options{
		Socket:  *socket,
		Version: version,
	})
	if err != nil {
		slog.Error("dusk-plugin-oci", "error", err)
		os.Exit(1)
	}
}
