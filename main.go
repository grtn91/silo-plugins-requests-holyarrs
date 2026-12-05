// Command silo-plugins-requests-holyarrs implements the Silo
// request_router.v1 capability backed by HolyArrs' native request API.
package main

import (
	_ "embed"

	"github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/runtime"

	"github.com/grtn91/silo-plugins-requests-holyarrs/internal/router"
)

var version string

//go:embed manifest.json
var manifestJSON []byte

func main() {
	runtime.ServeManifest(manifestJSON, version, runtime.CapabilityServers{
		RequestRouter: router.New(),
	})
}
